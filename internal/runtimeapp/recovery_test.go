package runtimeapp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"downplus/internal/engine"
	httpengine "downplus/internal/engine/http"
	"downplus/internal/task"
)

// Complete one real file sync + SQLite transaction, then terminate the test
// process without running any deferred closes. Never touch the desktop profile.
type interruptEngine struct{ engine.Engine }

func (e interruptEngine) Run(ctx context.Context, p engine.PreparedTask, report engine.Reporter) error {
	return e.Engine.Run(ctx, p, func(v engine.Progress) error {
		if err := report(v); err != nil {
			return err
		}
		if v.Segmented && v.Checkpoint != nil && len(v.Blocks) > 0 && v.Downloaded > 0 && v.Downloaded < v.Total {
			os.Exit(73)
		}
		return nil
	})
}

func TestProcessExitRecovery(t *testing.T) {
	if dir := os.Getenv("DOWNPLUS_TEST_CRASH_DIR"); dir != "" {
		client := &http.Client{Transport: &http.Transport{}}
		a, err := Open(dir, filepath.Join(dir, "files"), client, interruptEngine{&httpengine.Engine{Client: client}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = a.Create(task.Input{URL: os.Getenv("DOWNPLUS_TEST_CRASH_URL"), Name: "snapshot.dat", SpeedLimit: 2 << 20, MaxConnections: 2}); err != nil {
			t.Fatal(err)
		}
		<-time.After(20 * time.Second)
		t.Fatal("no interrupted checkpoint")
	}
	if testing.Short() {
		t.Skip("requires a child process and timed checkpoint")
	}
	data := make([]byte, 16<<20+129)
	for i := range data {
		data[i] = byte(i*37 + i/151 + i/7717)
	}
	dir := t.TempDir()
	var mu sync.Mutex
	var headers []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		headers = append(headers, r.Header.Get("Range"))
		mu.Unlock()
		w.Header().Set("ETag", `"immutable"`)
		http.ServeContent(w, r, "snapshot.dat", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessExitRecovery$")
	child.Env = append(os.Environ(), "DOWNPLUS_TEST_CRASH_DIR="+dir, "DOWNPLUS_TEST_CRASH_URL="+srv.URL+"/snapshot.dat")
	out, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 73 {
		t.Fatalf("unexpected exit %v: %s", err, out)
	}
	mu.Lock()
	headers = nil
	mu.Unlock()
	client := &http.Client{Transport: &http.Transport{}}
	a, err := Open(dir, filepath.Join(dir, "files"), client, engine.Router{"http": &httpengine.Engine{Client: client}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	list := a.List().Tasks
	if len(list) != 1 {
		t.Fatalf("recovered %d tasks", len(list))
	}
	rec := list[0]
	if rec.Status != task.Paused || !rec.Checkpoint.Sparse || !rec.Checkpoint.Interrupted || rec.Downloaded <= 0 || rec.Downloaded >= rec.Total {
		t.Fatalf("bad interrupted state: %+v", rec)
	}
	detail, err := a.Details(rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	var accounted int64
	for _, b := range detail.Blocks {
		accounted += b.Length
	}
	if accounted != rec.Downloaded {
		t.Fatalf("blocks %d != checkpoint %d", accounted, rec.Downloaded)
	}
	if err = a.SetSpeedLimit(rec.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err = a.Resume(rec.ID); err != nil {
		t.Fatal(err)
	}
	done := waitForDownload(t, a, rec.ID)
	if !done.Checkpoint.Sealed || done.Downloaded != int64(len(data)) {
		t.Fatal("unverified final state")
	}
	got, err := os.ReadFile(done.Path())
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file mismatch: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(headers) == 0 {
		t.Fatal("missing range requests")
	}
	for _, h := range headers {
		var from int64
		if _, err := fmt.Sscanf(h, "bytes=%d-", &from); err != nil {
			t.Fatalf("unexpected full GET %q", h)
		}
		to := int64(len(data)) - 1
		if _, end, _ := strings.Cut(h, "-"); end != "" {
			if _, err := fmt.Sscan(end, &to); err != nil {
				t.Fatal(err)
			}
		}
		for _, b := range detail.Blocks {
			start := b.Index * task.BlockSize
			if from < start+b.Length && to >= start {
				t.Fatalf("repeated committed bytes: %s overlaps %+v", h, b)
			}
		}
	}
	t.Logf("recovered %d bytes; fetched %d gaps; SHA256 %x", accounted, len(headers), sha256.Sum256(got))
}

func waitForDownload(t testing.TB, a *App, id string) task.Task {
	t.Helper()
	timeout := time.NewTimer(30 * time.Second)
	defer timeout.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		x, err := a.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		switch x.Status {
		case task.Completed:
			return x
		case task.Failed, task.NeedsAction, task.Cancelled, task.Paused:
			t.Fatalf("transfer terminated: %s %s", x.Status, x.Error)
		}
		select {
		case <-timeout.C:
			t.Fatalf("transfer timeout: %s", x.Status)
		case <-tick.C:
		}
	}
}
