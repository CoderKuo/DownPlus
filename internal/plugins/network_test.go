package plugins

import (
	"context"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNetworkBrokerNoExternalIO(t *testing.T) {
	p := Permissions{Network: []string{"api.example.org", "cdn.example.org"}}
	var calls int
	b := networkBroker{grant: p, transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			t.Fatal("non-anonymous request")
		}
		header := make(http.Header)
		body := `{"title":"sample"}`
		status := 200
		switch r.URL.Path {
		case "/metadata":
			status = 302
			header.Set("Location", "https://cdn.example.org/file")
			header.Set("Set-Cookie", "example=ignored")
		case "/file":
		case "/oversize":
			body = strings.Repeat("x", maxBody+1)
		case "/other":
			status = 302
			header.Set("Location", "https://not-approved.example.org/denied")
		case "/loop":
			status = 302
			header.Set("Location", "https://api.example.org/loop")
		default:
			t.Fatal("unapproved request")
		}
		return &http.Response{Request: r, StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	req := request{Operation: "resolve", Entry: "index.ts", Permissions: p, URL: sample,
		Source: `import {definePlugin} from '@downplus/sdk'
		export default definePlugin({async resolve(ctx,url) {
			const a=await ctx.http.getJSON('https://api.example.org/metadata')
			const b=await (await fetch('https://cdn.example.org/file')).json()
			return {title:a.title + '-' + b.title,formats:[{url:'https://cdn.example.org/file',quality:'original',extension:'pdf',size:1}]}
		}})`}
	r, err := runChild(t.Context(), context.Background(), req, b)
	var value Result
	if err != nil || calls != 3 || strictJSON(r.Value, &value) != nil || value.Title != "sample-sample" {
		t.Fatalf("broker response: %+v %v %d", r, err, calls)
	}
	_, err = b.get(t.Context(), "https://api.example.org/other")
	requireErr(t, err, ErrRuntime)
	if calls != 4 {
		t.Fatal("followed unauthorized origin")
	}
	_, err = b.get(t.Context(), "https://api.example.org/oversize")
	requireErr(t, err, ErrLimit)
	_, err = b.get(t.Context(), "https://api.example.org/loop")
	requireErr(t, err, ErrRuntime)
	if calls != 9 {
		t.Fatal("redirect budget", calls)
	}
	// Even a child with an incorrectly broad local manifest has no control over
	// the network policy of the application-side broker.
	req.Permissions.Network = []string{"api.example.org", "cdn.example.org"}
	b.grant.Network = []string{"cdn.example.org"}
	_, err = runChild(t.Context(), context.Background(), req, b)
	requireErr(t, err, ErrDenied)
	if calls != 9 {
		t.Fatal("worker determined policy")
	}
}

func TestHostAndAddressPolicy(t *testing.T) {
	p := Permissions{Network: []string{"cdn.example.org"}}
	for _, raw := range []string{"http://cdn.example.org/file", "https://user@cdn.example.org/", "https://cdn.example.org:444/", "https://cdn.example.org./file", "https://cdn.example.org.external.org/", "https://cdn.example.org#token", "https://cdn.example.org\\@example.org", "https://cdn.example.org:443/path\n", "https://cdn.example.org:/", "https://192.168.0.100/", "https://[::1]/", "file:///file"} {
		if p.allows(raw) {
			t.Fatalf("accepted %q", raw)
		}
	}
	if !p.allows("https://CDN.EXAMPLE.ORG:443/book.pdf") {
		t.Fatal("expected explicit HTTPS default port")
	}
	for _, a := range []string{"0.0.0.0", "127.0.0.1", "10.0.0.1", "192.168.0.2", "169.254.1.2", "100.64.0.1", "198.18.0.1", "239.1.1.1", "255.255.255.255", "::1", "::ffff:127.0.0.1", "fd00::1", "fe80::1", "2001:db8::1", "2002::1", "64:ff9b::1"} {
		if publicIP(netip.MustParseAddr(a)) {
			t.Fatalf("accepted %q", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !publicIP(netip.MustParseAddr(a)) {
			t.Fatalf("denied public address %q", a)
		}
	}
	if _, err := p.dial(t.Context(), "tcp", "unapproved.example.org:443"); err != ErrDenied {
		t.Fatalf("unapproved dial: %v", err)
	}
}
