package httpengine

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func TestNoSpacePreservesPartial(t *testing.T) {
	data := contents(4096)
	p := partial(t, "https://example.org/data", data, len(data), `"etag"`)
	if _, err := availableSpace(p.Task.Directory); err != nil {
		t.Skip(err)
	}
	p.Task.Total = math.MaxInt64
	err := run(p)
	issue(t, err, "io")
	if err.Error() != noSpace().Error() {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Partial(), data)
	if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
		t.Fatalf("unexpected output %v", err)
	}
}

func TestReservationRejectsImpossibleResponseSize(t *testing.T) {
	data := contents(8192)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"same"`)
		w.Header().Set("Content-Length", fmt.Sprint(int64(math.MaxInt64)))
		if r.Header.Get("Range") != "" {
			w.Header().Set("Content-Length", "1")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(data), len(data), int64(math.MaxInt64)))
			w.WriteHeader(http.StatusPartialContent)
		}
		w.Write([]byte{'x'})
	}))
	defer srv.Close()
	for _, prefix := range []int{0, len(data)} {
		p := partial(t, srv.URL, data, prefix, `"same"`)
		if _, err := availableSpace(p.Task.Directory); err != nil {
			t.Skip(err)
		}
		p.Task.Total = -1
		err := run(p)
		issue(t, err, "io")
		if err.Error() != noSpace().Error() {
			t.Fatal(err)
		}
		checkFile(t, p.Task.Partial(), data[:prefix])
	}
}

func TestReservationInterruptedTransfer(t *testing.T) {
	const prefix = 175083
	data := contents(5<<20 + 31)
	log := &logRequests{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		w.Header().Set("ETag", `"same"`)
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.Write(data[:prefix]) // Deliberately interrupt the advertised body.
			return
		}
		http.ServeContent(w, r, "x.dat", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	p := partial(t, srv.URL, data, 0, "")
	p.Task.Total = -1
	err := New().Run(t.Context(), p, func(ev engine.Progress) error {
		if ev.Checkpoint != nil {
			p.Task.Checkpoint = *ev.Checkpoint
			p.Task.Total, p.Task.Downloaded = ev.Total, ev.Downloaded
			p.Blocks = append(p.Blocks, ev.Blocks...)
		}
		return nil
	})
	issue(t, err, "network")
	if p.Task.Checkpoint.Sealed || p.Task.Checkpoint.Sparse || p.Task.Downloaded != prefix || p.Task.Total != int64(len(data)) ||
		len(p.Blocks) != 1 || p.Blocks[0] != (task.Block{Length: prefix, Hash: blake3.Sum256(data[:prefix])}) {
		t.Fatalf("incorrect checkpoint: %d/%d, %+v, %+v", p.Task.Downloaded, p.Task.Total, p.Task.Checkpoint, p.Blocks)
	}
	checkFile(t, p.Task.Partial(), data[:prefix])
	if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
		t.Fatalf("published after short body: %v", err)
	}
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
	if ranges, _ := log.get(); len(ranges) != 2 || ranges[1] != fmt.Sprintf("bytes=%d-", prefix) {
		t.Fatal(ranges)
	}
}

func TestReservationDoesNotShrinkUnconfirmedTail(t *testing.T) {
	data := contents(128 << 10)
	url, _ := server(t, data[:65536], `"same"`)
	p := partial(t, url, data, 8192, `"same"`)
	p.Task.Total = -1
	if err := os.WriteFile(p.Task.Partial(), data, 0600); err != nil {
		t.Fatal(err)
	}
	issue(t, run(p), "io")
	checkFile(t, p.Task.Partial(), data)
}

func TestSparseBoundaryIntegrity(t *testing.T) {
	n := int(task.BlockSize)
	data := contents(6 * n)
	url, _ := server(t, data, `"stable"`)
	p := partial(t, url, data, 5*n, `"stable"`)
	p.Blocks = append(p.Blocks[:2], p.Blocks[3:]...)
	p.Task.Downloaded -= task.BlockSize
	p.Task.Checkpoint.Sparse = true
	p.Task.Checkpoint.Interrupted = true
	data[n+17] ^= 1
	if err := os.WriteFile(p.Task.Partial(), data[:5*n], 0600); err != nil {
		t.Fatal(err)
	}
	data[n+17] ^= 1
	if err := run(p); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
}
