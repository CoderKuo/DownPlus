package httpengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
	"golang.org/x/net/http/httpproxy"
)

func TestSegmentPlanCoverageAndCaps(t *testing.T) {
	for _, tc := range []struct {
		size      int64
		max, want int
	}{
		{-1, 0, 1}, {8<<20 - 1, 8, 1}, {8 << 20, 0, 2}, {32 << 20, 0, 4}, {128 << 20, 0, 8},
		{1 << 40, 3, 3}, {1 << 40, 1, 1}, {1 << 40, 0, 8}, {-1, 64, 1}, {8<<20 - 1, 64, 1},
		{64 << 20, 16, 16}, {128 << 20, 32, 32}, {256 << 20, 64, 64}, {256<<20 - 1, 64, 63},
		{1 << 40, 16, 16}, {1 << 40, 32, 32}, {1 << 40, 64, 64}, {1 << 40, 1000, 64},
	} {
		s := session{total: tc.size, t: task.Task{Input: task.Input{MaxConnections: tc.max}}}
		if n := s.workerCount(); n != tc.want {
			t.Fatalf("%+v: got %d", tc, n)
		}
	}
	s := session{total: 512 << 20, count: 448 << 20, t: task.Task{Input: task.Input{MaxConnections: 64}}}
	if n := s.workerCount(); n != 16 {
		t.Fatalf("resume must use remaining size, got %d workers", n)
	}
	s.unconfirmedEnd = 1
	if n := s.workerCount(); n != 1 {
		t.Fatalf("unconfirmed contiguous tail used %d workers", n)
	}
	for _, n := range []int{2, 4, 8, 16, 32, 64} {
		for _, size := range []int64{8 << 20, 32<<20 + 1, 489<<20 + 130, 100 << 30} {
			q := segmentQueue{gaps: []interval{{123456, size}}, workers: n}
			start := int64(123456)
			for part, ok := q.next(); ok; part, ok = q.next() {
				if part.start != start || part.end <= part.start || part.end > size || part.end != size && part.end%task.BlockSize != 0 {
					t.Fatal(part, start, size)
				}
				start = part.end
			}
			if start != size {
				t.Fatalf("missing %d bytes", size-start)
			}
		}
	}
}

func TestHostBudget(t *testing.T) {
	var budget HostBudget
	var releases []func()
	fill := func(ctx context.Context, count int) {
		t.Helper()
		for range count {
			release, err := budget.acquire(ctx, "a", true)
			if err != nil {
				t.Fatal(err)
			}
			releases = append(releases, release)
		}
	}
	blocked := func(ctx context.Context) {
		t.Helper()
		wait, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		defer cancel()
		if _, err := budget.acquire(wait, "a", true); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected to queue until cancellation, got %v", err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	fill(ctx, 16)
	blocked(ctx)
	blocked(context.WithValue(ctx, segmentWorkersKey{}, 8))
	high := context.WithValue(ctx, segmentWorkersKey{}, 64)
	fill(high, 48)
	blocked(high)
	other, err := budget.acquire(ctx, "b", false)
	if err != nil {
		t.Fatal(err)
	}
	other()
	other()
	for _, release := range releases {
		release()
		release()
	}
	if len(budget.hosts) != 0 {
		t.Fatal("leaked host budget")
	}
}

// Stop after both workers have delivered a full prefix to appendAt and
// asked for more data. Synchronizing on reads avoids relying on network timing.
type observeRoundTrip struct {
	inner      http.RoundTripper
	atBoundary func()
}

func (o observeRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := o.inner.RoundTrip(r)
	if err == nil {
		resp.Body = &observePrefix{ReadCloser: resp.Body, atBoundary: o.atBoundary}
	}
	return resp, err
}

type observePrefix struct {
	io.ReadCloser
	read       int
	atBoundary func()
}

func (o *observePrefix) Read(p []byte) (int, error) {
	if o.read == 384<<10 && o.atBoundary != nil {
		o.atBoundary()
		o.atBoundary = nil
	}
	n, err := o.ReadCloser.Read(p)
	o.read += n
	return n, err
}
func TestSegmentedPauseResumeOnlyGapsViaProxy(t *testing.T) {
	data := contents(19<<20 + 307)
	const tag = `"stable"`
	var phase atomic.Int32
	ranges := &logRequests{}
	// Leave two partially written blocks in flight. The second write extends
	// apparent file length past the hole in the first logical block.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "files.invalid" {
			t.Error("unexpected route")
		}
		w.Header().Set("ETag", tag)
		if phase.Load() != 0 {
			ranges.record(r)
			http.ServeContent(w, r, "x.dat", time.Time{}, bytes.NewReader(data))
			return
		}
		var off int
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		} else {
			if r.Header.Get("If-Range") != tag || r.Header.Get("Range") != "bytes=4194304-8388607" {
				t.Error(r.Header.Get("Range"))
			}
			off = 4 << 20
			w.Header().Set("Content-Length", fmt.Sprint(task.BlockSize))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 4194304-8388607/%d", len(data)))
			w.WriteHeader(206)
		}
		w.Write(data[off : off+(384<<10)])
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	e := New()
	e.Client.Transport.(*http.Transport).Proxy = proxySelector(httpproxy.Config{}, func() (manualProxy, error) { return manualProxy{server: srv.URL}, nil })
	p := partial(t, "http://files.invalid/x.dat", data, 0, "")
	p.Task.Total = -1
	p.Task.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
	p.Task.MaxConnections = 2
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var atBoundary atomic.Int32
	tr := e.Client.Transport
	e.Client.Transport = observeRoundTrip{tr, func() {
		if atBoundary.Add(1) == 2 {
			cancel()
		}
	}}
	seen := map[int64]task.Block{}
	var peak int
	var sparse bool
	var last int64
	err := e.Run(ctx, p, func(ev engine.Progress) error {
		peak = max(peak, ev.Connections)
		if ev.Downloaded < last || ev.Downloaded > int64(len(data)) {
			t.Error("nonmonotonic progress", last, ev.Downloaded)
		}
		last = ev.Downloaded
		if ev.Checkpoint != nil {
			p.Task.Checkpoint = *ev.Checkpoint
			p.Task.Total = ev.Total
			p.Task.Downloaded = ev.Downloaded
			sparse = ev.Checkpoint.Sparse
			for _, b := range ev.Blocks {
				seen[b.Index] = b
				if b.Hash != blake3.Sum256(data[b.Start():b.End()]) {
					t.Error("bad prefix digest")
				}
			}
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || !sparse || peak != 2 || len(seen) != 2 || p.Task.Downloaded != 768<<10 {
		t.Fatal(err, sparse, peak, len(seen), p.Task.Downloaded)
	}
	p.Blocks = []task.Block{seen[0], seen[1]}
	if !p.Task.Checkpoint.Sparse || p.Blocks[1].End() <= p.Task.Downloaded {
		t.Fatal("sparse checkpoint missing")
	}
	// Simulate an uncommitted out-of-order tail after a crash.
	if err := os.Truncate(p.Task.Partial(), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	p.Task.Checkpoint.Interrupted = true
	e.Client.Transport = tr
	phase.Store(1)
	var fromProxy int
	if err := e.Run(context.Background(), p, func(ev engine.Progress) error {
		if ev.Route == task.SystemProxy {
			fromProxy++
		}
		if ev.Downloaded < last {
			t.Errorf("stale worker snapshot: %d < %d", ev.Downloaded, last)
		}
		last = ev.Downloaded
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p.Task.Path(), data)
	got, conds := ranges.get()
	if len(got) < 3 || len(got) != fromProxy {
		t.Fatal(got, fromProxy)
	}
	var requested int64
	for i, h := range got {
		var a, b int64
		if _, err := fmt.Sscanf(h, "bytes=%d-%d", &a, &b); err != nil || conds[i] != tag {
			t.Fatal(h, conds[i])
		}
		for _, saved := range p.Blocks {
			if a < saved.End() && b >= saved.Start() {
				t.Fatal("re-requested saved data", h, saved)
			}
		}
		requested += b + 1 - a
	}
	if requested+p.Task.Downloaded != int64(len(data)) {
		t.Fatal("wrong union", requested, got)
	}
}

func TestSegmentFallbackOnlyBeforeNewWrites(t *testing.T) {
	data := contents(9<<20 + 5)
	for _, mode := range []string{"none", "ignored", "malformed", "busy", "strict", "single", "unknown"} {
		t.Run(mode, func(t *testing.T) {
			log := &logRequests{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				log.record(r)
				if r.Header.Get("Range") != "" {
					switch mode {
					case "malformed":
						w.Header().Set("Content-Range", "bytes 0-15/20")
						w.WriteHeader(206)
						w.Write(data[:16])
						return
					case "busy":
						w.WriteHeader(429)
						return
					}
				}
				if mode == "none" {
					w.Header().Set("Accept-Ranges", "none")
				}
				if mode != "unknown" {
					w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				}
				w.Write(data)
			}))
			defer srv.Close()
			p := partial(t, srv.URL, data, 0, "")
			p.Task.Total = -1
			p.Task.MaxConnections = 64
			if mode == "single" {
				p.Task.MaxConnections = 1
			}
			if mode == "strict" {
				p.Task.Policy = task.Strict
			}
			if err := run(p); err != nil {
				t.Fatal(err)
			}
			checkFile(t, p.Task.Path(), data)
			req, _ := log.get()
			want := 1
			if mode == "ignored" || mode == "malformed" || mode == "busy" {
				want = 2
			}
			if len(req) != want || req[0] != "" {
				t.Fatal(req)
			}
			if mode == "ignored" {
				p = partial(t, srv.URL, data, 1111, `"before"`)
				issue(t, run(p), "range")
				checkFile(t, p.Task.Partial(), data[:1111])
			}
		})
	}
}

func TestLateInvalidSegmentDoesNotPublish(t *testing.T) {
	data := contents(15 << 20)
	for _, mode := range []string{"version", "length", "offset", "full", "incomplete", "busy"} {
		t.Run(mode, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", `"a"`)
				if strings.HasPrefix(r.Header.Get("Range"), "bytes=8388608-") {
					switch mode {
					case "version":
						w.Header().Set("ETag", `"b"`)
					case "length":
						w.Header().Set("Content-Length", fmt.Sprint(7<<20))
						w.Header().Set("Content-Range", "bytes 8388608-15728639/15728641")
						w.WriteHeader(206)
						return
					case "offset":
						w.Header().Set("Content-Range", "bytes 8388607-15728638/15728640")
						w.WriteHeader(206)
						return
					case "full":
						w.Header().Set("Content-Length", fmt.Sprint(len(data)))
						w.Write(data)
						return
					case "incomplete":
						w.Header().Set("Content-Range", "bytes 8388608-15728639/15728640")
						w.Header().Set("Content-Length", fmt.Sprint(7<<20))
						w.WriteHeader(206)
						w.Write(data[8<<20 : 9<<20])
						return
					case "busy":
						w.Header().Set("Retry-After", "7")
						w.WriteHeader(503)
						return
					}
				}
				http.ServeContent(w, r, "x", time.Time{}, bytes.NewReader(data))
			}))
			defer srv.Close()
			p := partial(t, srv.URL, data, 0, "")
			p.Task.Total = -1
			err := run(p)
			want := "range"
			if slices.Contains([]string{"version", "length"}, mode) {
				want = "conflict"
			}
			if mode == "incomplete" || mode == "busy" {
				want = "network"
			}
			issue(t, err, want)
			if mode == "busy" && err.(*engine.Problem).RetryAfter != 7*time.Second {
				t.Fatal(err)
			}
			if _, err := os.Stat(p.Task.Path()); !os.IsNotExist(err) {
				t.Fatal("published invalid data")
			}
		})
	}
}
