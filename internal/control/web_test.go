package control

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Opt in to the real Chromium smoke test with DOWNPLUS_BROWSER_TEST=1 after
// installing the existing desktop Playwright dependencies and Chromium. A fresh
// profile, two disposable listeners, local responses, and a throwaway token only.
func TestWebConsole(t *testing.T) {
	if os.Getenv("DOWNPLUS_BROWSER_TEST") != "1" {
		t.Skip("set DOWNPLUS_BROWSER_TEST=1 to run Playwright")
	}
	var attempts atomic.Int32
	f := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow.zip":
			<-r.Context().Done()
			return
		case "/retry.zip":
			if attempts.Add(1) == 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		io.WriteString(w, "local data")
	}))
	srv := httptest.NewUnstartedServer(nil)
	api, err := New(f.manager, f.events, "http://"+srv.Listener.Addr().String(), f.token, "")
	if err != nil {
		t.Fatal(err)
	}
	// The extension has a fixed loopback endpoint. The browser test intercepts
	// that request and forwards it to this ephemeral test-only listener instead.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/browser" {
			r.Host = f.origin.Host
			f.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
	srv.Start()
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "web_test.mjs", srv.URL, t.TempDir())
	cmd.Stdin = strings.NewReader(f.token + "\n" + f.browser)
	out, err := cmd.CombinedOutput()
	log := strings.NewReplacer(f.token, "[token]", f.browser, "[browser-token]").Replace(string(out))
	if err != nil {
		t.Fatalf("Chromium: %v\n%s", err, log)
	}
	if len(f.manager.List().Tasks) != 4 {
		t.Fatal("extension request did not reach the daemon")
	}
	t.Log(log)
}
