package httpengine

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func TestPrioritySplitsOnlyAfterRetirement(t *testing.T) {
	const b = task.BlockSize
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	c := engine.NewTransferControl(2)
	s := &session{control: c, total: 28 * b, connections: 2, report: func(engine.Progress) error { return nil }}
	first := &flight{part: interval{0, 8 * b}, pos: 80, open: true, prefix: true, cancel: func() { t.Error("lost first block") }}
	child, stop := context.WithCancel(ctx)
	defer stop()
	second := &flight{part: interval{8 * b, 16 * b}, pos: 8*b + 33, open: true, cancel: stop}
	p := segmentPool{ctx: ctx, cancel: cancel, s: s, live: map[*flight]bool{first: true, second: true}, setting: 2, queue: segmentQueue{gaps: []interval{{16 * b, 28 * b}}, workers: 2}, window: newWindow(time.Now(), 0, 2, false)}
	c.Prioritize(14*b + 1)
	p.reschedule(time.Now())
	if child.Err() == nil || first.retiring || len(p.queue.gaps) != 1 {
		t.Fatal("did not isolate active seek", p.queue)
	}
	second.err = context.Canceled
	p.collect(second)
	q, ok := p.queue.next()
	if !ok || q.start != 14*b {
		t.Fatal("seeked block not first", q)
	}
	c.Prioritize(26*b + 1)
	p.reschedule(time.Now())
	q2, ok := p.queue.next()
	if !ok || q2.start != 26*b {
		t.Fatal("queued seek ignored", q2)
	}
	seen := map[int64]bool{}
	bytes := int64(0)
	for _, piece := range append([]interval{q, q2}, p.queue.gaps...) {
		bytes += piece.end - piece.start
		for i := piece.start / b; i <= (piece.end-1)/b; i++ {
			if seen[i] {
				t.Fatalf("duplicate block %d", i)
			}
			seen[i] = true
		}
	}
	if bytes != 20*b-33 || len(seen) != 20 {
		t.Fatal(bytes, seen)
	}
}

func TestDiagnosticFallbackEvidence(t *testing.T) {
	data := contents(8 << 20)
	for _, mode := range []string{"ignored", "unsupported", "probe-backoff", "strict"} {
		t.Run(mode, func(t *testing.T) {
			var probes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "unsupported" {
					w.Header().Set("Accept-Ranges", "none")
				}
				if r.Header.Get("Range") != "" {
					probes.Add(1)
					if mode == "probe-backoff" {
						w.Header().Set("Retry-After", "45")
						w.WriteHeader(429)
						return
					}
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				_, _ = w.Write(data)
			}))
			defer srv.Close()
			job, err := task.New(task.Input{URL: srv.URL + "/x", Directory: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "strict" {
				job.Policy = task.Strict
			}
			c := engine.NewTransferControl(0)
			if err := run(engine.PreparedTask{Task: job, Control: c}); err != nil {
				t.Fatal(err)
			}
			stats := c.Stats()
			if stats.Mode != mode || stats.Target != 1 || stats.Replaced != 0 || stats.Cells != "ss" || stats.Synced != int64(len(data)) {
				t.Fatal(stats)
			}
			want := int32(1)
			if mode == "strict" || mode == "unsupported" {
				want = 0
			}
			if probes.Load() != want {
				t.Fatal(probes.Load())
			}
		})
	}
}

func TestReplaceStalledHTTPRangeOnLoopback(t *testing.T) {
	if os.Getenv("DOWNPLUS_VERIFY_RANGES") != "1" {
		t.Skip("opt in to the real ten second stall")
	}
	const b = task.BlockSize
	const left = 211123
	data := contents(8 << 20)
	log := &logRequests{}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.record(r)
		h := r.Header.Get("Range")
		w.Header().Set("ETag", `"fixed"`)
		if h == "" {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
			w.(http.Flusher).Flush()
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			for pos := int64(0); pos < b; pos += 32 << 10 {
				select {
				case <-tick.C:
				case <-r.Context().Done():
					return
				case <-ctx.Done():
					return
				}
				if _, err := w.Write(data[pos : pos+32<<10]); err != nil {
					return
				}
			}
			return
		}
		if strings.HasPrefix(h, fmt.Sprintf("bytes=%d-", b)) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", b, 2*b-1, 2*b))
			w.Header().Set("Content-Length", fmt.Sprint(b))
			w.WriteHeader(206)
			_, _ = w.Write(data[b : b+left])
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-ctx.Done():
			}
			return
		}
		mirrorServe(w, r, data, `"fixed"`)
	}))
	defer srv.Close()
	defer cancel()
	job, err := task.New(task.Input{URL: srv.URL + "/stall", Directory: t.TempDir(), MaxConnections: 2})
	if err != nil {
		t.Fatal(err)
	}
	c := engine.NewTransferControl(2)
	err = New().Run(ctx, engine.PreparedTask{Task: job, Control: c}, func(engine.Progress) error { return nil })
	got, _ := log.get()
	if err != nil || c.Stats().Replaced != 1 || len(got) != 3 || got[2] != (interval{b + left, 2 * b}).header() {
		t.Fatalf("got %v, %+v, %v", got, c.Stats(), err)
	}
	checkFile(t, job.Path(), data)
}
