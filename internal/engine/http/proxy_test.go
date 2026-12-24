package httpengine

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
	"golang.org/x/net/http/httpproxy"
)

func TestProxySelection(t *testing.T) {
	cfg := manualProxy{server: "http=127.0.0.1:8100; https=127.0.0.1:8200", except: "<local>;*.intranet.test;10.*;192.168.0.0/16;secure.test:443;https://cdn.test"}
	read := func() (manualProxy, error) { return cfg, nil }
	for _, tc := range []struct{ target, env, noProxy, want string }{
		{"https://github.com/", "", "", "http://127.0.0.1:8200"},
		{"https://release-assets.githubusercontent.com/", "", "", "http://127.0.0.1:8200"},
		{"http://example.test/", "", "", "http://127.0.0.1:8100"},
		{"https://example.test/", "localhost:9001", "", "http://localhost:9001"},
		{"https://example.test/", "localhost:9001", "example.test", ""},
		{"https://mirror.example.test/", "", ".example.test", ""},
		{"https://secure.test/", "", "", ""}, {"https://secure.test:444/", "", "", "http://127.0.0.1:8200"},
		{"https://node.intranet.test/", "", "", ""}, {"http://printer/", "", "", ""},
		{"http://10.0.1.2/", "", "", ""}, {"https://192.168.5.1/", "", "", ""},
		{"http://localhost:6060/", "", "", ""}, {"https://[::1]/", "", "", ""},
		{"https://cdn.test/", "", "", ""}, {"http://cdn.test/", "", "", "http://127.0.0.1:8100"},
	} {
		req, err := http.NewRequest(http.MethodGet, tc.target, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := proxySelector(httpproxy.Config{HTTPSProxy: tc.env, NoProxy: tc.noProxy}, read)(req)
		if err != nil {
			t.Fatal(err)
		}
		var actual string
		if got != nil {
			actual = got.String()
		}
		if actual != tc.want {
			t.Errorf("%s: got %q, want %q", tc.target, actual, tc.want)
		}
	}
	cfg.server = "127.0.0.1:7890"
	req, _ := http.NewRequest(http.MethodGet, "https://example.test/", nil)
	resolve := proxySelector(httpproxy.Config{}, read)
	if u, err := resolve(req); err != nil || u == nil || u.Host != "127.0.0.1:7890" {
		t.Fatal("no system proxy")
	}
	cfg.server = "localhost:99999"
	if _, err := resolve(req); !errors.Is(err, errProxyConfig) {
		t.Fatal("silently fell back to direct")
	}
	cfg.server = ""
	if u, err := resolve(req); u != nil || err != nil {
		t.Fatal("did not detect disabled proxy")
	}
}

// Both destinations are synthetic. The only real connection is to the local test server.
func TestProxyFollowsRedirectAndResumes(t *testing.T) {
	var first, second atomic.Int32
	data := contents(1 << 20)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !r.URL.IsAbs() || r.Header.Get("Range") == "" {
			t.Error("expected proxied Range")
			w.WriteHeader(400)
			return
		}
		switch r.URL.Hostname() {
		case "source.invalid":
			first.Add(1)
			http.Redirect(w, r, "http://cdn.invalid/result", 302)
		case "cdn.invalid":
			second.Add(1)
			http.ServeContent(w, r, "result", time.Time{}, bytes.NewReader(data))
		default:
			t.Error("unexpected destination")
			w.WriteHeader(404)
		}
	}))
	defer proxy.Close()
	p := partial(t, "http://source.invalid/file", data, 512<<10, "")
	e := New()
	tr := e.Client.Transport.(*http.Transport)
	tr.Proxy = proxySelector(httpproxy.Config{}, func() (manualProxy, error) { return manualProxy{server: proxy.URL}, nil })
	var routes []task.Route
	err := e.Run(context.Background(), p, func(p engine.Progress) error {
		if p.Route != "" {
			routes = append(routes, p.Route)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
	if first.Load() == 0 || first.Load() != second.Load() || len(routes) != 2*int(first.Load()) || slices.ContainsFunc(routes, func(r task.Route) bool { return r != task.SystemProxy }) {
		t.Fatal("redirect did not follow proxy", first.Load(), second.Load(), routes)
	}
}

func TestHTTPSProxyAuthDoesNotFallBackOrLeak(t *testing.T) {
	var calls atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "example.invalid:443" {
			t.Error("missing HTTPS tunnel request")
		}
		calls.Add(1)
		w.WriteHeader(407)
	}))
	defer proxy.Close()
	e := New()
	tr := e.Client.Transport.(*http.Transport)
	tr.Proxy = proxySelector(httpproxy.Config{HTTPSProxy: proxy.URL}, func() (manualProxy, error) { t.Fatal("unexpected system fallback"); return manualProxy{}, nil })
	p := partial(t, "https://example.invalid/?private=value", nil, 0, "")
	p.Task.Total = -1
	var route task.Route
	err := e.Run(context.Background(), p, func(p engine.Progress) error { route = p.Route; return nil })
	issue(t, err, "proxy")
	if calls.Load() != 1 || route != task.EnvProxy || strings.Contains(err.Error(), "private") {
		t.Fatal(calls.Load(), route, err)
	}
}

func TestFailureReasonHasNoURL(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&net.DNSError{Err: "lookup", Name: "secret"}, "DNS"},
		{&net.OpError{Op: "proxyconnect", Err: errors.New("secret")}, "代理"},
		{context.DeadlineExceeded, "响应超时"},
	} {
		got := requestFailure(&url.Error{Op: "Get", URL: "https://secret.invalid/", Err: tc.err}).Error()
		if strings.Contains(got, "secret") || !strings.Contains(got, tc.want) {
			t.Fatal(got)
		}
	}
}

// Optional on-device diagnostic: resolve locally; never dial or reveal proxy endpoints.
func TestLocalProxyDecision(t *testing.T) {
	if os.Getenv("DOWNPLUS_CHECK_PROXY") != "1" {
		t.Skip("local opt-in only")
	}
	for _, host := range []string{"github.com", "release-assets.githubusercontent.com"} {
		req, _ := http.NewRequest(http.MethodGet, "https://"+host+"/", nil)
		var route task.Route
		ctx := context.WithValue(req.Context(), routeKey{}, routeObserver(func(r task.Route) error { route = r; return nil }))
		u, err := New().Client.Transport.(*http.Transport).Proxy(req.WithContext(ctx))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("%s route=%s proxySelected=%t", host, route, u != nil)
	}
}
