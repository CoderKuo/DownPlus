package httpengine

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/limiter"
	"downplus/internal/task"
)

func TestAdaptiveWindowUsesMeasurements(t *testing.T) {
	now := time.Unix(0, 0)
	var bytes int64
	w := newWindow(now, bytes, 8, true)
	check := func(rate, limit int64, target int, decision string) {
		t.Helper()
		now = now.Add(2 * time.Second)
		bytes += rate * 2
		w.sample(now, bytes, limit, w.target)
		if w.target != target || w.decision != decision {
			t.Fatalf("rate=%d got %+v, want %d/%s", rate, w, target, decision)
		}
	}
	check(100, 0, 3, "trial")
	check(103, 0, 2, "no-gain")
	for range 3 {
		check(110, 0, 2, "steady")
	}
	for i := 3; i <= 8; i++ {
		check(int64(i*100), 0, i, "trial")
	}
	check(900, 0, 8, "steady")
	check(1000, 0, 8, "steady")
	check(400, 0, 7, "slower")
	for i := 6; i >= 1; i-- {
		check(400, 420, i, "limited")
	}
	check(401, 420, 1, "limited")
	if newWindow(now, bytes, 64, false).target != 64 {
		t.Fatal("manual ceiling was clamped")
	}
	if (&session{total: 10 << 30}).workerCount() != 8 {
		t.Fatal("automatic ceiling")
	}
}

func TestAdaptiveBoundedCoverage(t *testing.T) {
	const total = 1<<48 + 17
	c := engine.NewTransferControl(0)
	s := session{total: total, control: c, segmented: true}
	s.initMap()
	v := s.mapView
	if v.n != 128 || v.total != total {
		t.Fatal(v)
	}
	v.add(0, v.width, true)
	v.add(v.width, v.width+5, true)
	v.add(2*v.width, 2*v.width+4, false)
	v.add(127*v.width, total, true)
	f := &flight{part: interval{3 * v.width, 4 * v.width}, pos: 3 * v.width, open: true}
	s.display(map[*flight]bool{f: true})
	cells := c.Stats().Cells
	if len(cells) != 128 || !strings.HasPrefix(cells, "spwa.") || cells[127] != 's' {
		t.Fatal(cells)
	}
	v.saved = v.written
	s.display(nil)
	if !strings.HasPrefix(c.Stats().Cells, "spp..") {
		t.Fatal(c.Stats())
	}
}

// Freeze only the response bodies. Header delivery and client-side cancellation
// remain real, so this catches oversubscription, stalled workers and new GETs.
func TestAdjustLiveHTTPWithoutRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	const size = int64(1 << 30)
	var full atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"stable"`)
		if h := r.Header.Get("Range"); h != "" {
			var start, last int64
			if _, err := fmt.Sscanf(h, "bytes=%d-%d", &start, &last); err != nil || last >= size || last < start || r.Header.Get("If-Range") != `"stable"` {
				t.Errorf("bad range %q", h)
				w.WriteHeader(416)
				return
			}
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, last, size))
			w.Header().Set("Content-Length", fmt.Sprint(last-start+1))
			w.WriteHeader(206)
		} else {
			full.Add(1)
			w.Header().Set("Content-Length", fmt.Sprint(size))
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-ctx.Done():
		}
	}))
	defer srv.Close()
	defer cancel()
	job, err := task.New(task.Input{URL: srv.URL + "/live", Directory: t.TempDir(), MaxConnections: 8})
	if err != nil {
		t.Fatal(err)
	}
	c := engine.NewTransferControl(8)
	done := make(chan error, 1)
	changes := make(chan int, 256)
	go func() {
		done <- New().Run(ctx, engine.PreparedTask{Task: job, Control: c}, func(p engine.Progress) error {
			if p.Status == task.Downloading {
				changes <- p.Connections
			}
			return nil
		})
	}()
	for _, pair := range [][2]int{{8, 8}, {64, 64}, {1, 1}, {0, 2}, {8, 8}} {
		c.SetMaximum(pair[0])
	wait:
		for {
			select {
			case n := <-changes:
				if n == pair[1] {
					break wait
				}
			case err := <-done:
				t.Fatalf("stopped at %v: %v", pair, err)
			case <-ctx.Done():
				t.Fatalf("timeout waiting for %v: %+v", pair, c.Stats())
			}
		}
	}
	cancel()
	if err := <-done; err != context.Canceled {
		t.Fatalf("cancel: %v", err)
	}
	if full.Load() != 1 {
		t.Fatalf("%d new GETs", full.Load())
	}
}

func TestSingleStreamPromotesAndKeepsPrefix(t *testing.T) {
	data := contents(14 << 20)
	address, log := server(t, data, `"same"`)
	job, err := task.New(task.Input{URL: address + "/promote", Directory: t.TempDir(), MaxConnections: 1})
	if err != nil {
		t.Fatal(err)
	}
	c := engine.NewTransferControl(1)
	var split bool
	err = New().Run(t.Context(), engine.PreparedTask{Task: job, Control: c}, func(p engine.Progress) error {
		if p.Status == task.Downloading {
			c.SetMaximum(8)
		}
		split = split || p.Segmented
		return nil
	})
	if err != nil || !split {
		t.Fatalf("promote: %v, %+v", err, c.Stats())
	}
	checkFile(t, job.Path(), data)
	ranges, _ := log.get()
	if len(ranges) < 2 || ranges[0] != "" {
		t.Fatal(ranges)
	}
	for _, r := range ranges[1:] {
		if r == "" || strings.HasPrefix(r, "bytes=0-") {
			t.Fatal(ranges)
		}
	}
}

func TestStalledRangeOnlyRequeuesUnwrittenSuffix(t *testing.T) {
	now := time.Unix(1000, 0)
	limit := limiter.New(1024)
	s := &session{limits: limiter.Pair{Global: limit}, total: 40 << 20, connections: 2, report: func(engine.Progress) error { return nil }}
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	worker, stop := context.WithCancel(ctx)
	defer stop()
	f := &flight{part: interval{4 << 20, 8 << 20}, pos: 5 << 20, open: true, cancel: stop, advanced: now.Add(-30 * time.Second)}
	p := segmentPool{s: s, ctx: ctx, cancel: cancel, automatic: true, window: newWindow(now, 0, 4, true), queue: segmentQueue{workers: 4}, live: map[*flight]bool{f: true}, lastAdvance: now}
	p.reschedule(now)
	if worker.Err() != nil {
		t.Fatal("throttled worker was replaced")
	}
	limit.Set(0)
	p.reschedule(now)
	if worker.Err() == nil || len(p.queue.gaps) > 0 || s.stats.Replaced != 1 {
		t.Fatal("premature reassignment or missing cancel")
	}
	f.err = network()
	p.collect(f)
	part, ok := p.queue.next()
	if !ok || part != (interval{5 << 20, 8 << 20}) || ctx.Err() != nil {
		t.Fatalf("wrong retry %+v", part)
	}
	s.stats.Replaced = 3
	f.retiring = false
	p.live[f] = true
	p.reschedule(now)
	if f.retiring {
		t.Fatal("unbounded retries")
	}
	f.retiring = true
	f.err = conflict("changed")
	p.collect(f)
	issue(t, context.Cause(ctx), "conflict")
}

// A busy runner can be slower than the configured limit. Exercise the actual
// scheduler and its published decision with two known samples, not wall time.
func TestAdaptiveSharedLimitDecision(t *testing.T) {
	now := time.Unix(1000, 0)
	c := engine.NewTransferControl(0)
	s := &session{
		control: c, total: 12 << 20, connections: 2,
		limits: limiter.Pair{Global: limiter.New(3 << 20), Task: limiter.New(10 << 20)},
	}
	worker, cancel := context.WithCancel(t.Context())
	defer cancel()
	prefix := &flight{prefix: true, open: true, part: interval{0, 4 << 20}}
	ranged := &flight{open: true, part: interval{4 << 20, 8 << 20}, cancel: cancel}
	pool := segmentPool{
		s: s, automatic: true, window: newWindow(now, 0, s.workerCount(), true),
		live: map[*flight]bool{prefix: true, ranged: true},
	}
	sample := func(downloaded int64) engine.TransferStats {
		now = now.Add(2 * time.Second)
		s.count = downloaded
		pool.reschedule(now)
		pool.snapshot()
		return c.Stats()
	}
	if stats := sample(4 << 20); stats.Decision != "steady" || stats.Target != 2 || worker.Err() != nil {
		t.Fatalf("below the shared limit (2 MiB/s): %+v", stats)
	}
	if stats := sample(10 << 20); stats.Decision != "limited" || stats.Target != 1 || worker.Err() == nil || prefix.retiring {
		t.Fatalf("at the shared limit (3 MiB/s): %+v", stats)
	}
}

func TestAdaptiveSharedLimitOnLoopback(t *testing.T) {
	data := bytes.Repeat([]byte{0x37}, 12<<20)
	address, _ := server(t, data, `"a"`)
	job, err := task.New(task.Input{URL: address + "/limited", Directory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	c := engine.NewTransferControl(0)
	global := limiter.New(3 << 20)
	local := limiter.New(10 << 20)
	start := time.Now()
	peak := 0
	err = New().Run(t.Context(), engine.PreparedTask{Task: job, Control: c, GlobalLimit: global, TaskLimit: local}, func(p engine.Progress) error {
		peak = max(peak, p.Connections)
		return nil
	})
	elapsed, stats := time.Since(start), c.Stats()
	// Both connections must share the cap. Slower transfers need not saturate it.
	if err != nil || peak != 2 || stats.Mode != "segmented" || stats.Synced != int64(len(data)) || elapsed < 3600*time.Millisecond {
		t.Fatalf("limit: %v, elapsed=%s, peak=%d, %+v", err, elapsed, peak, stats)
	}
	checkFile(t, job.Path(), data)
}
