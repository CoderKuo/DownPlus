package core

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func openManager(t *testing.T, dir string) *Manager {
	t.Helper()
	return openManagerWithEngine(t, dir, httpengine.New(), nil)
}

func openManagerWithEngine(t *testing.T, dir string, downloader engine.Engine, emit func(Delta)) *Manager {
	t.Helper()
	db, err := storage.Open(filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(db, downloader, dir, emit)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m
}
func awaitTask(t *testing.T, m *Manager, id string, condition func(task.Task) bool) task.Task {
	t.Helper()
	timer := time.NewTimer(12 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		x, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if condition(x) {
			return x
		}
		select {
		case <-tick.C:
		case <-timer.C:
			t.Fatalf("timeout: %s %s %d: %s", x.Status, x.Issue, x.Downloaded, x.Error)
		}
	}
}
func stopped(t *testing.T, m *Manager, id string, status task.Status) task.Task {
	t.Helper()
	x := awaitTask(t, m, id, func(y task.Task) bool { return !active(y.Status) })
	if x.Status != status {
		t.Fatalf("got %s: %s (want %s)", x.Status, x.Error, status)
	}
	return x
}

func TestPauseExitMoveRefreshAndResume(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("local range test"), 750000)
	const initial = 5 << 20
	var plain atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/expired" {
			w.WriteHeader(403)
			return
		}
		if r.Header.Get("Range") == "" {
			plain.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:initial])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.URL.Path == "/wrong" {
			w.Header().Set("ETag", `"other"`)
			bad := bytes.Clone(data)
			bad[0] ^= 1
			http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(bad))
			return
		}
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	m := openManager(t, dir)
	defer m.Close()
	if err := m.Create(task.Input{URL: srv.URL + "/file.bin", MaxConnections: 1, ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256(data))}); err != nil {
		t.Fatal(err)
	}
	x := m.List().Tasks[0]
	id := x.ID
	// Wait until the HTTP handler stalls after the initial transfer. The bytes
	// are observable on disk, not necessarily reflected in a scheduled UI event.
	awaitTask(t, m, id, func(x task.Task) bool { st, err := os.Stat(x.Partial()); return err == nil && st.Size() == initial })
	if err := m.Pause(id); err != nil {
		t.Fatal(err)
	}
	if err := m.Pause(id); err != nil {
		t.Fatal(err)
	}
	x = stopped(t, m, id, task.Paused)
	if x.Downloaded != initial {
		t.Fatal(x.Downloaded)
	}
	blocks, err := m.store.Blocks(id)
	if err != nil || len(blocks) != 2 || blocks[1].Length != 1<<20 {
		t.Fatal(blocks, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManager(t, dir)
	defer m.Close()
	x = stopped(t, m, id, task.Paused)
	moved := filepath.Join(t.TempDir(), filepath.Base(x.Partial()))
	if err := os.Rename(x.Partial(), moved); err != nil {
		t.Fatal(err)
	}
	if err := m.Resume(id); err != nil {
		t.Fatal(err)
	}
	if y := stopped(t, m, id, task.NeedsAction); y.Issue != "missing" {
		t.Fatal(y.Issue)
	}
	if err := m.UpdateURL(id, srv.URL+"/expired"); err != nil {
		t.Fatal(err)
	}
	stopped(t, m, id, task.NeedsAction)
	if err := m.Relocate(id, moved); err != nil {
		t.Fatal(err)
	}
	if y := stopped(t, m, id, task.NeedsAction); y.Issue != "auth" {
		t.Fatal(y.Issue)
	}
	if err := m.UpdateURL(id, srv.URL+"/wrong"); err != nil {
		t.Fatal(err)
	}
	y := stopped(t, m, id, task.NeedsAction)
	if y.Issue != "conflict" || y.Checkpoint.Resource != x.Checkpoint.Resource || y.Downloaded != initial {
		t.Fatal("unconfirmed address replaced checkpoint", y.Issue)
	}
	if m.TryResume(id) == nil {
		t.Fatal("allowed conflict override")
	}
	if err := m.UpdateURL(id, srv.URL+"/good"); err != nil {
		t.Fatal(err)
	}
	if err := m.Resume(id); err != nil {
		t.Fatal(err)
	}
	finished := stopped(t, m, id, task.Completed)
	got, err := os.ReadFile(finished.Path())
	if err != nil || !bytes.Equal(got, data) || finished.SHA256 != x.ExpectedSHA256 || plain.Load() != 1 {
		t.Fatal("resume corrupted content or re-downloaded", err, plain.Load())
	}
	if err := m.Remove(id); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(finished.Path()); err != nil {
		t.Fatal(err)
	}
}

func TestThrottledRetryCanBePaused(t *testing.T) {
	var called atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	m := openManager(t, t.TempDir())
	defer m.Close()
	if err := m.Create(task.Input{URL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	id := m.List().Tasks[0].ID
	waiting := awaitTask(t, m, id, func(y task.Task) bool { return y.Status == task.RetryWait })
	if waiting.Retry == nil || waiting.Retry.Attempt != 1 || waiting.Retry.Limit != maxRetries || waiting.Retry.At < time.Now().Add(110*time.Second).UnixMilli() || waiting.Route != task.Direct {
		t.Fatalf("incorrect retry state: %+v route=%s", waiting.Retry, waiting.Route)
	}
	if err := m.Pause(id); err != nil {
		t.Fatal(err)
	}
	stopped(t, m, id, task.Paused)
	if err := m.Restart(id); err != nil {
		t.Fatal(err)
	}
	s := m.List()
	if len(s.Tasks) != 2 || s.Tasks[0].Name == s.Tasks[1].Name {
		t.Fatal("restart reused an existing path")
	}
}

func TestNetworkBackoffAndFilenameProtection(t *testing.T) {
	var tries atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		w.Write([]byte("new"))
	}))
	defer srv.Close()
	dir := t.TempDir()
	name := filepath.Join(dir, "result.txt")
	if err := os.WriteFile(name, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	m := openManager(t, dir)
	defer m.Close()
	if err := m.Create(task.Input{URL: srv.URL + "/result.txt"}); err != nil {
		t.Fatal(err)
	}
	id := m.List().Tasks[0].ID
	waiting := awaitTask(t, m, id, func(y task.Task) bool { return y.Status == task.RetryWait })
	if err := m.SetSpeedLimit(id, 4096); err != nil {
		t.Fatal(err)
	}
	out := stopped(t, m, id, task.Completed)
	if out.SpeedLimit != 4096 || waiting.Retry == nil || out.Retry == nil || *out.Retry != *waiting.Retry || out.Retry.Attempt != 1 || out.Retry.Reason == "" || out.Error != "" {
		t.Fatal("failed to preserve last retry reason separately")
	}
	got, err := os.ReadFile(name)
	if err != nil || string(got) != "keep" || out.Path() == name || tries.Load() != 2 {
		t.Fatal("overwrote destination or did not retry", err)
	}
}

func TestNewTaskWaitingForHeadersIsConnecting(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			return
		case <-release:
		}
		w.Write([]byte("ok"))
	}))
	defer srv.Close()
	m := openManager(t, t.TempDir())
	defer m.Close()
	if err := m.Create(task.Input{URL: srv.URL + "/test"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("no request")
	}
	x := m.List().Tasks[0]
	if x.Status != task.Connecting || x.Route != task.Direct || x.Downloaded != 0 {
		t.Fatal(x.Status, x.Route, x.Downloaded)
	}
	close(release)
	stopped(t, m, x.ID, task.Completed)
}
