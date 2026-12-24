package runtimeapp

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	httpengine "downplus/internal/engine/http"
	"downplus/internal/storage"
	"downplus/internal/task"
)

// Opt-in tests use only a temporary SQLite database and loopback. These are
// scheduler measurements, NOT cold desktop startup, WebView memory or WAN speed.
func TestHistoryScale(t *testing.T) {
	if os.Getenv("DOWNPLUS_HISTORY_TEST") != "1" {
		t.Skip("set DOWNPLUS_HISTORY_TEST=1 for 100,000 tasks")
	}
	const count = 100_000
	dir, root := t.TempDir(), t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	batch := make([]task.Task, 1000)
	for i := 0; i < count; i += len(batch) {
		for j := range batch {
			name := "item-" + strconv.Itoa(i+j) + ".dat"
			v, err := task.New(task.Input{Directory: root, URL: "https://example.invalid/" + name})
			if err != nil {
				t.Fatal(err)
			}
			v.CreatedAt = int64(i + j)
			v.Status = task.Completed
			v.Downloaded = 1048576
			v.Total = v.Downloaded
			v.Checkpoint.Sealed = true
			batch[j] = v
		}
		if err := db.InsertBatch(batch); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	started := time.Now()
	eng := httpengine.New()
	a, err := Open(dir, root, eng.Client, eng, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	opened := time.Since(started)
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	started = time.Now()
	snap := a.List()
	listed := time.Since(started)
	if len(snap.Tasks) != count {
		t.Fatal(len(snap.Tasks))
	}
	for _, v := range snap.Tasks {
		if v.Status != task.Completed || !v.Checkpoint.Sealed {
			t.Fatalf("corrupt task %s", v.ID)
		}
	}
	started = time.Now()
	body, err := json.Marshal(snap)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d records; reopen %v, scheduler live heap %.1f MiB, snapshot %v, JSON %.1f MiB in %v", count, opened, float64(stats.HeapAlloc)/(1<<20), listed, float64(len(body))/(1<<20), time.Since(started))
}

func TestLoopbackSoak(t *testing.T) {
	raw := os.Getenv("DOWNPLUS_SOAK")
	if raw == "" {
		t.Skip("set DOWNPLUS_SOAK=30s or 72h and a matching go test -timeout")
	}
	duration, err := time.ParseDuration(raw)
	if err != nil || duration < time.Second || duration > 72*time.Hour {
		t.Fatal("set a duration of 1s to 72h")
	}
	data := bytes.Repeat([]byte("local-downplus-test."), 3277)
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "x", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	eng := &httpengine.Engine{Client: srv.Client()}
	a, err := Open(t.TempDir(), t.TempDir(), eng.Client, eng, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	var n int
	start := time.Now()
	last := start
	for time.Since(start) < duration {
		group := make([]task.Input, 5)
		for i := range group {
			group[i] = task.Input{URL: fmt.Sprintf("%s/%d.dat", srv.URL, n+i), ExpectedSHA256: hash}
		}
		if err := a.CreateBatch(group); err != nil {
			t.Fatal(err)
		}
		current := a.List().Tasks
		if len(current) != len(group) {
			t.Fatal(len(current))
		}
		for _, v := range current {
			x := waitForDownload(t, a, v.ID)
			if x.SHA256 != hash || !x.Checkpoint.Sealed {
				t.Fatal("unexpected content")
			}
			if err := a.RemoveWithFile(x.ID); err != nil {
				t.Fatal(err)
			}
			n++
		}
		if time.Since(last) >= time.Minute {
			t.Logf("elapsed=%v transfers=%d goroutines=%d", time.Since(start), n, runtime.NumGoroutine())
			last = time.Now()
		}
		// Keep a long run bounded in both storage and disk writes.
		if duration >= time.Minute {
			select {
			case <-time.After(5 * time.Second):
			case <-t.Context().Done():
				t.Fatal(t.Context().Err())
			}
		}
	}
	if len(a.List().Tasks) != 0 {
		t.Fatal("tasks left over")
	}
	t.Logf("verified and removed %d loopback transfers in %v", n, time.Since(start))
}

func BenchmarkLoopback(b *testing.B) {
	payload := bytes.Repeat([]byte("0123456789abcdef"), 4<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"bench"`)
		http.ServeContent(w, r, "bench.bin", time.Time{}, bytes.NewReader(payload))
	}))
	defer srv.Close()
	eng := &httpengine.Engine{Client: srv.Client()}
	a, err := Open(b.TempDir(), b.TempDir(), eng.Client, eng, nil)
	if err != nil {
		b.Fatal(err)
	}
	defer a.Close()
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := a.Create(task.Input{URL: srv.URL + "/bench.bin"}); err != nil {
			b.Fatal(err)
		}
		x := waitForDownload(b, a, a.List().Tasks[0].ID)
		b.StopTimer()
		if x.Downloaded != int64(len(payload)) || !x.Segmented {
			b.Fatal("missing segmented payload")
		}
		if err := a.RemoveWithFile(x.ID); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
	}
}
