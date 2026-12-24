package control

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/core"
	"downplus/internal/runtimeapp"
	"downplus/internal/task"
)

const sourceURL = "http://files.example.org/data.bin?signature=do-not-expose"

type fixture struct {
	*API
	dir, token, browser string
}

func setup(t *testing.T, handler http.Handler) fixture {
	t.Helper()
	if handler == nil {
		handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "fixture data") })
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	// External-looking URLs exercise input validation; all payload traffic is
	// redirected by this test-only transport to an isolated local HTTP server.
	client := DownloadClient()
	client.Transport.(guardedTransport).DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
	}
	dir := t.TempDir()
	events := &Events{}
	app, err := runtimeapp.OpenDaemon(t.TempDir(), dir, events.Publish, client)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.Close(); err != nil {
			t.Error(err)
		}
	})
	token, err := protocol.LoadToken(filepath.Join(t.TempDir(), "access"), true)
	if err != nil {
		t.Fatal(err)
	}
	browser, err := protocol.LoadToken(filepath.Join(t.TempDir(), "browser"), true)
	if err != nil {
		t.Fatal(err)
	}
	api, err := New(app.Manager, events, protocol.DefaultServer, token, browser)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{api, dir, token, browser}
}

func (f fixture) request(t *testing.T, path, body string, status int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = protocol.DefaultListen
	r.Header.Set("Authorization", "Bearer "+f.token)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	if w.Code != status {
		t.Fatalf("%s: status %d, want %d (%s)", path, w.Code, status, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("cache or CORS settings")
	}
	result := w.Body.String()
	for _, secret := range []string{f.token, f.browser, "files.example.org", "do-not-expose", f.dir, `"directory"`, `"url"`} {
		if strings.Contains(result, secret) {
			t.Fatal("response contained a secret")
		}
	}
	return result
}

func (f fixture) await(t *testing.T, id string, status task.Status) task.Task {
	t.Helper()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		v, err := f.manager.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status == status {
			return v
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatalf("status=%s, want %s", v.Status, status)
		}
	}
}

func TestHTTPConnectionBounds(t *testing.T) {
	f := setup(t, nil)
	for _, n := range []int{-1, 65} {
		f.request(t, "/api/tasks", fmt.Sprintf(`{"tasks":[{"url":"%s","startPaused":true,"maxConnections":%d}]}`, sourceURL, n), 422)
	}
	if len(f.manager.List().Tasks) != 0 {
		t.Fatal("invalid caps left tasks behind")
	}
	f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`","startPaused":true,"maxConnections":64}]}`, 201)
	if got := f.manager.List().Tasks[0].MaxConnections; got != 64 {
		t.Fatalf("got %d connections, want 64", got)
	}
}

func TestLifecycle(t *testing.T) {
	f := setup(t, nil)
	created := f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`","startPaused":true},{"url":"http://files.example.org/second","name":"other.bin","startPaused":true}]}`, 201)
	var result protocol.Created
	if json.Unmarshal([]byte(created), &result) != nil || len(result.IDs) != 2 {
		t.Fatal("missing IDs")
	}
	var state protocol.State
	if json.Unmarshal([]byte(f.request(t, "/api/tasks", "", 200)), &state) != nil || !state.Snapshot || len(state.Tasks) != 2 {
		t.Fatal("expected snapshot")
	}
	id := result.IDs[0]
	if !strings.Contains(f.request(t, "/api/tasks/"+id, "", 200), `"status":"paused"`) {
		t.Fatal("unexpected status")
	}
	f.request(t, "/api/actions", `{"action":"global-limit","speedLimit":4096}`, 204)
	for _, action := range []string{`"limit","speedLimit":2048`, `"priority","priority":1`, `"policy","policy":"strict"`, `"cancel"`} {
		f.request(t, "/api/actions", `{"id":"`+id+`","action":`+action+`}`, 204)
	}
	v := f.await(t, id, task.Cancelled)
	if v.SpeedLimit != 2048 || v.Priority != 1 || v.Policy != task.Strict || f.manager.List().GlobalSpeedLimit != 4096 {
		t.Fatal("settings not applied")
	}
	f.request(t, "/api/actions", `{"action":"resume","id":"`+id+`"}`, 204)
	v = f.await(t, id, task.Completed)
	f.request(t, "/api/actions", `{"action":"remove","id":"`+id+`"}`, 204)
	if data, err := os.ReadFile(v.Path()); err != nil || string(data) != "fixture data" {
		t.Fatal("removing the record changed the file", err)
	}
	f.request(t, "/api/tasks/"+id, "", 404)
}

func TestPauseAndRetry(t *testing.T) {
	started := make(chan struct{}, 1)
	f := setup(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wait" {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/expired" {
			w.WriteHeader(403)
			return
		}
		io.WriteString(w, "ok")
	}))
	f.request(t, "/api/tasks", `{"tasks":[{"url":"http://files.example.org/wait"}]}`, 201)
	id := f.manager.List().Tasks[0].ID
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request not started")
	}
	f.request(t, "/api/actions", `{"action":"remove","id":"`+id+`"}`, 409)
	f.request(t, "/api/actions", `{"action":"pause","id":"`+id+`"}`, 204)
	f.await(t, id, task.Paused)
	f.request(t, "/api/actions", `{"action":"update-url","id":"`+id+`","url":"http://files.example.org/expired"}`, 204)
	first := f.await(t, id, task.NeedsAction)
	f.request(t, "/api/actions", `{"action":"retry","id":"`+id+`"}`, 204)
	if f.await(t, id, task.NeedsAction).Revision <= first.Revision {
		t.Fatal("retry skipped")
	}
	f.request(t, "/api/actions", `{"action":"update-url","id":"`+id+`","url":"`+sourceURL+`"}`, 204)
	f.await(t, id, task.Completed)
}

func TestNoLocalActions(t *testing.T) {
	f := setup(t, nil)
	for _, bad := range []string{`"directory":"/tmp"`, `"http3":true`, `"mirrors":["http://127.0.0.1/"]`, `"sourceURL":"https://example.org"`, `"pluginId":"evil"`, `"username":"user"`, `"seed":true`, `"command":"not-allowed"`} {
		f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`",`+bad+`}]}`, 400)
	}
	for _, bad := range []string{"../file", "a/b", `..\file`, ".ssh", "a:stream", "a.downplus", "x\u202efdp"} {
		f.request(t, "/api/tasks", fmt.Sprintf(`{"tasks":[{"url":"%s","name":%q}]}`, sourceURL, bad), 422)
	}
	for _, bad := range []string{"http://127.0.0.1/", "http://192.168.2.3/file", "file:///etc/passwd", "ftp://example.org/x", "magnet:?xt=urn:btih:abc"} {
		f.request(t, "/api/tasks", fmt.Sprintf(`{"tasks":[{"url":"%s"},{"url":"%s"}]}`, sourceURL, bad), 422)
	}
	f.request(t, "/api/tasks", `{"tasks":[]}`, 400)
	f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`"},{"url":"`+sourceURL+`"}]}`, 409)
	f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`"}]}{}`, 400)
	f.request(t, "/api/tasks", strings.Repeat("x", protocol.MaxBody+1), 413)
	f.request(t, "/api/actions", `{"action":"remove","id":"../file"}`, 400)
	f.request(t, "/api/actions", `{"action":"global-limit","speedLimit":-1}`, 400)
	f.request(t, "/api/actions", `{"action":"global-limit"}`, 400)
	f.request(t, "/api/actions", `{"action":"remove","id":"A","deleteFiles":true}`, 400)
	f.request(t, "/api/actions", `{"action":"update-url","id":"A","url":"http://localhost/"}`, 400)
	if len(f.manager.List().Tasks) != 0 {
		t.Fatal("invalid batch partially created")
	}
}

func TestAccessBoundary(t *testing.T) {
	f := setup(t, nil)
	if _, err := New(f.manager, f.events, protocol.DefaultServer, "bad", ""); err == nil {
		t.Fatal("accepted weak key")
	}
	if _, err := New(f.manager, f.events, protocol.DefaultServer, f.token, f.token); err == nil {
		t.Fatal("accepted repeated key")
	}
	if _, err := New(f.manager, f.events, "https://example.org", f.token, f.browser); err == nil {
		t.Fatal("remote browser enabled")
	}
	ext := "chrome-extension://" + strings.Repeat("a", 32)
	for _, v := range []struct {
		path, host, origin, key string
		status                  int
	}{
		{"/api/tasks", protocol.DefaultListen, "", "", 401},
		{"/api/tasks", protocol.DefaultListen, "", f.browser, 401},
		{"/api/tasks", "invalid.example.org", "", f.token, 403},
		{"/api/tasks", protocol.DefaultListen, "https://invalid.example.org", f.token, 403},
		{"/api/tasks", protocol.DefaultListen, ext, f.token, 403},
		{"/api/tasks?token=ignored", protocol.DefaultListen, "", f.token, 400},
		{"/api/browser", protocol.DefaultListen, ext, f.token, 401},
		{"/api/browser", protocol.DefaultListen, "null", f.browser, 403},
		{"/api/browser", protocol.DefaultListen, ext, f.browser, 201},
	} {
		r := httptest.NewRequest("POST", v.path, strings.NewReader(`{"url":"`+sourceURL+`"}`))
		r.Host = v.host
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", v.origin)
		r.Header.Set("Authorization", "Bearer "+v.key)
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Code != v.status {
			t.Errorf("%s: status %d, want %d", v.path, w.Code, v.status)
		}
	}
	if len(f.manager.List().Tasks) != 1 {
		t.Fatal("unexpected task count")
	}
	for _, path := range []string{"/", "/app.js", "/client.js", "/app.css", "/downplus.svg"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Host = protocol.DefaultListen
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Code != 200 || w.Body.Len() < 100 || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
			t.Fatal(path)
		}
		if path == "/downplus.svg" && (w.Header().Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(w.Body.String(), "<svg ")) {
			t.Fatal("invalid web mark")
		}
	}
	f.request(t, "/../downplus.db", "", 404)
	f.request(t, "/access.token", "", 404)
}

func TestStateStream(t *testing.T) {
	f := setup(t, nil)
	srv := httptest.NewServer(f.API)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	r, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events", nil)
	r.Host = protocol.DefaultListen
	r.Header.Set("Authorization", "Bearer "+f.token)
	res, err := srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	decoder := json.NewDecoder(res.Body)
	var first, next protocol.State
	if err := decoder.Decode(&first); err != nil || !first.Snapshot {
		t.Fatal("no initial snapshot", err)
	}
	f.request(t, "/api/tasks", `{"tasks":[{"url":"`+sourceURL+`","startPaused":true}]}`, 201)
	if err := decoder.Decode(&next); err != nil || next.Sequence <= first.Sequence || len(next.Tasks) != 1 || next.Tasks[0].Status != "paused" {
		t.Fatal("missing delta", err)
	}
}

func TestBoundedSubscriptions(t *testing.T) {
	e := &Events{}
	ch, stop := e.subscribe()
	defer stop()
	for i := 1; i < 8; i++ {
		_, cancel := e.subscribe()
		defer cancel()
	}
	if ch, _ := e.subscribe(); ch != nil {
		t.Fatal("unbounded subscribers")
	}
	for i := 1; i <= 50; i++ {
		e.Publish(core.Delta{Sequence: int64(i)})
	}
	if d := <-ch; d.Sequence != 50 {
		t.Fatal("stale events pinned")
	}
}
