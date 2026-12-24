package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestBrowserResources(t *testing.T) {
	if os.Getenv("DOWNPLUS_BROWSER_TEST") != "1" {
		t.Skip("set DOWNPLUS_BROWSER_TEST=1 to run Playwright")
	}
	// setup uses temporary keys and redirects every payload to a local fixture.
	// Only the intercepted browser API route reaches this disposable listener.
	f := setup(t, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/browser" || r.Method != http.MethodPost {
			t.Error("unexpected test listener request")
			http.NotFound(w, r)
			return
		}
		r.Host = f.origin.Host
		f.ServeHTTP(w, r)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "resources_test.mjs", srv.URL, t.TempDir())
	cmd.Stdin = strings.NewReader(f.browser)
	out, err := cmd.CombinedOutput()
	log := strings.ReplaceAll(string(out), f.browser, "[browser-token]")
	if err != nil {
		t.Fatalf("Chromium: %v\n%s", err, log)
	}
	if len(f.manager.List().Tasks) != 2 {
		t.Fatal("expected exactly two confirmed downloads")
	}
	t.Log(log)
}
