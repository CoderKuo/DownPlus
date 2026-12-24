package httpengine

import (
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

// Size thresholds cap the user's maximum. Don't split an unknown-size stream
// or an old, uncommitted contiguous tail that still needs byte comparisons.
func (s *session) workerCount() int {
	if s.total < 0 || s.unconfirmedEnd > 0 {
		return 1
	}
	n := s.maxConnections()
	if n > task.DefaultMaxConnections {
		// Explicit high concurrency only. Budget at least one complete 4 MiB
		// block per worker, using the remaining bytes (also on sparse resumes).
		blocks := (s.total - s.count) / task.BlockSize
		return int(max(1, min(int64(n), int64(task.MaxHTTPConnections), blocks)))
	}
	if n == 0 {
		n = task.DefaultMaxConnections
	}
	switch remaining := s.total - s.count; {
	case remaining < 8<<20:
		return 1
	case remaining < 32<<20:
		return min(n, 2)
	case remaining < 128<<20:
		return min(n, 4)
	default:
		return n
	}
}

// A normal GET doubles as the first transfer. Only switch to concurrent
// writes after the server actually returns a valid 206 for a disjoint range.
// On servers ignoring ranges the original response remains available as-is.
func (s *session) start() error {
	r, err := s.request(nil)
	if err != nil {
		return err
	}
	defer r.Close()
	if err = s.reserveSpace(); err != nil {
		return err
	}
	canPromote := s.maxConnections() == 1
	if workers := s.workerCount(); workers > 1 && !r.noRanges {
		used, err := s.split([]interval{{0, s.total}}, workers, r, true)
		if used || err != nil {
			return err
		}
	}
	if err = s.stream(r, 0, canPromote); err != nil {
		return err
	}
	s.total = s.count
	return nil
}

// Jobs are made lazily, from the complement of the SQLite block map. Large
// gaps start with longer requests (up to 32 MiB); the tail is divided more
// finely so a faster worker can claim work left by slower connections.
type segmentQueue struct {
	gaps    []interval
	workers int
}

func (q *segmentQueue) next() (interval, bool) {
	if len(q.gaps) == 0 {
		return interval{}, false
	}
	gap := &q.gaps[0]
	first, last := gap.start/task.BlockSize, (gap.end-1)/task.BlockSize
	blocks := last - first + 1
	n := min(int64(8), max(int64(1), blocks/int64(q.workers*2)))
	part := *gap
	if blocks > n {
		part.end = (first + n) * task.BlockSize
		if gap.end-part.end < task.BlockSize {
			part.end = gap.end
		}
	}
	if part.end == gap.end {
		q.gaps = q.gaps[1:]
	} else {
		gap.start = part.end
	}
	return part, true
}

func (s *session) split(gaps []interval, workers int, initial *response, authorized bool) (bool, error) {
	if s.t.Policy == task.Strict && initial != nil && !strong(s.remote.ETag) && s.remote.SHA256 == "" && s.remote.SHA512 == "" && s.t.ExpectedSHA256 == "" && s.t.ExpectedSHA512 == "" {
		s.fallback("strict")
		return false, nil
	}
	q := segmentQueue{gaps: append([]interval(nil), gaps...), workers: workers}
	if len(q.gaps) == 0 {
		return false, nil
	}
	if tail := &q.gaps[len(q.gaps)-1]; tail.end < 0 {
		tail.end = s.total
	}
	first, ok := q.next()
	if !ok {
		return false, nil
	}
	second, ok := q.next()
	if !ok {
		return false, nil
	}
	probe := first
	if initial != nil {
		probe = second
	}
	// Do not issue a second full GET if If-Range was ignored on a new task.
	var ranged *response
	var err error
	if initial != nil {
		tag := ""
		if strong(s.remote.ETag) {
			tag = s.remote.ETag
		}
		ranged, err = s.fetch(&probe, tag)
		if ranged == nil && err == nil {
			s.fallback("ignored")
			return false, nil
		}
	} else {
		ranged, err = s.request(&probe)
	}
	if err != nil {
		var p *engine.Problem
		if initial != nil && errors.As(err, &p) && (p.Issue == "range" || p.Issue == "network" || p.Issue == "auth") {
			if p.RetryAfter > 0 {
				s.fallback("probe-backoff")
			} else if err == ignoredRange {
				s.fallback("ignored")
			} else {
				s.fallback("probe-" + p.Issue)
			}
			return false, nil
		}
		if err == ignoredRange && len(gaps) == 1 && gaps[0].end < 0 {
			return false, nil
		}
		return false, err
	}
	defer ranged.Close()
	if ranged.complete {
		return false, badRange()
	}
	if !authorized {
		if err := s.authorize(); err != nil {
			return false, err
		}
	}
	if err := s.ctx.Err(); err != nil {
		return false, err
	}
	s.segmented = true
	s.initMap()
	// Persist sparse mode before writing out of order, even if killed before
	// the first timed checkpoint. A hole is not an unconfirmed stream tail.
	if err := s.commit(false); err != nil {
		return true, err
	}
	ctx, cancel := context.WithCancelCause(s.ctx)
	defer cancel(nil)
	pool := segmentPool{s: s, ctx: ctx, cancel: cancel, queue: q, live: make(map[*flight]bool), done: make(chan *flight, task.MaxHTTPConnections)}
	pool.automatic = task.Protocol(s.t.URL) == "http"
	if pool.automatic && len(q.gaps) > 0 && len(s.t.Mirrors) > 0 {
		pool.mirrors = s.prepareMirrors(ctx)
	}
	pool.setting = s.maxConnections()
	pool.window = newWindow(time.Now(), s.count, s.workerCount(), pool.setting == 0 && pool.automatic)
	return true, pool.run(first, second, initial, ranged)
}

// Each request owns its network state. The mutex only covers allocation,
// metadata acceptance, file writes and checkpoint reporting, not network I/O.
type segmentPool struct {
	mu          sync.Mutex
	s           *session
	ctx         context.Context
	cancel      context.CancelCauseFunc
	queue       segmentQueue
	window      adaptiveWindow
	setting     int
	automatic   bool
	lastAdvance time.Time
	live        map[*flight]bool
	done        chan *flight
	mirrors     *mirrorPool
}

func (p *segmentPool) request(ctx context.Context, part interval) (*response, error) {
	p.mu.Lock()
	s := p.s
	child := &session{ctx: ctx, client: s.client, t: s.t, limits: s.limits, count: s.count, high: s.high, total: s.total, remote: s.remote}
	p.mu.Unlock()
	// The proxy callback may run repeatedly on redirects. Do not replace
	// aggregate byte counts with a worker's stale snapshot or reset its speed.
	child.report = func(ev engine.Progress) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		ev.Downloaded = s.count
		ev.Total = s.total
		ev.Segmented = true
		if s.connections > 0 {
			ev.Status = task.Downloading
			ev.Connections = s.connections
			ev.Speed = s.writer.speed
		}
		return s.report(ev)
	}
	r, err := p.mirrors.request(ctx, child, part)
	if err != nil {
		return nil, err
	}
	if r.complete {
		r.Close()
		return nil, badRange()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := s.validate(child.remote, child.total); err != nil {
		r.Close()
		return nil, err
	}
	// New validators discovered by a sibling must not get lost if this
	// request started before its headers arrived.
	if s.remote.ETag == "" {
		s.remote.ETag = child.remote.ETag
	}
	if s.remote.Modified == "" {
		s.remote.Modified = child.remote.Modified
	}
	if s.remote.SHA256 == "" {
		s.remote.SHA256 = child.remote.SHA256
	}
	if s.remote.SHA512 == "" {
		s.remote.SHA512 = child.remote.SHA512
	}
	return r, nil
}

// The initial 200 is deliberately stopped at the first split. For all other
// responses validate both header bounds and the actual response length.
func transfer(ctx context.Context, r *response, part interval, prefixOnly bool, write func(int64, []byte) error) error {
	buf := make([]byte, 128<<10)
	pos := part.start
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		want := int64(len(buf))
		if part.end >= 0 {
			if pos == part.end && prefixOnly {
				return nil
			}
			want = min(want, max(int64(1), part.end-pos))
		}
		n, err := r.read(buf[:want])
		if part.end >= 0 && int64(n) > part.end-pos {
			return badRange()
		}
		if n > 0 {
			if err := write(pos, buf[:n]); err != nil {
				return err
			}
			pos += int64(n)
		}
		if err == io.EOF {
			if part.end >= 0 && pos != part.end {
				return network()
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}
