package httpengine

import (
	"errors"
	"time"

	"downplus/internal/engine"
	"downplus/internal/task"
)

// The initial workerCount is a ceiling, not a measurement. Test one extra
// request at a time. Reject an unprofitable trial and wait before trying again.
type adaptiveWindow struct {
	target, ceiling, previous int
	last, cooldown            time.Time
	bytes                     int64
	baseline                  float64
	decision                  string
}

func newWindow(now time.Time, bytes int64, ceiling int, automatic bool) adaptiveWindow {
	w := adaptiveWindow{target: ceiling, ceiling: ceiling, last: now, bytes: bytes, decision: "manual"}
	if automatic {
		w.target = min(ceiling, 2)
		w.decision = "sampling"
	}
	return w
}

func (w *adaptiveWindow) sample(now time.Time, bytes, rate int64, active int) {
	elapsed := now.Sub(w.last)
	if elapsed < 1500*time.Millisecond {
		return
	}
	speed := float64(bytes-w.bytes) / elapsed.Seconds()
	w.last, w.bytes = now, bytes
	if active != w.target {
		return
	}
	switch {
	case rate > 0 && speed >= 0.85*float64(rate):
		w.target = max(1, w.target-1)
		w.decision = "limited"
	case w.previous > 0 && speed < w.baseline*1.07:
		w.target = w.previous
		w.decision = "no-gain"
	case w.baseline > 0 && speed < w.baseline*0.72:
		w.target = max(1, w.target-1)
		w.decision = "slower"
	case speed <= 0:
		return
	default:
		w.previous = 0
		w.decision = "steady"
		if now.After(w.cooldown) && w.target < w.ceiling {
			w.previous = w.target
			w.target++
			w.decision = "trial"
		}
		w.baseline = speed
		return
	}
	w.baseline, w.previous = 0, 0
	w.cooldown = now.Add(6 * time.Second)
}

func (s *session) maxConnections() int {
	if s.control != nil {
		return s.control.Maximum()
	}
	return s.t.MaxConnections
}

// A single ongoing GET can be promoted without discarding its prefix. Do not
// probe a resource twice if it refused Range, and never promote an open tail
// whose length or validator was not established.
var promoted = errors.New("remaining body consumed by segment coordinator")

func (s *session) stream(r *response, start int64, allowPromotion bool) error {
	s.stats.Target, s.stats.Ceiling = 1, 1
	if s.stats.Mode == "checking" || s.stats.Mode == "" {
		switch {
		case r.noRanges:
			s.stats.Mode = "unsupported"
		case s.total < 0:
			s.stats.Mode = "unknown"
		case s.maxConnections() == 1:
			s.stats.Mode = "single"
		case s.unconfirmedEnd > 0:
			s.stats.Mode = "recovering"
		default:
			s.stats.Mode = "small"
		}
	}
	allowPromotion = allowPromotion && s.control != nil && !r.noRanges && s.stats.Mode == "single" && r.end == s.total
	s.initMap()
	s.streamPos = start
	s.display(nil)
	if err := s.progress(1); err != nil {
		return err
	}
	last := time.Now()
	err := transfer(s.ctx, r, interval{start, r.end}, false, func(pos int64, data []byte) error {
		if s.control.TakePriority() >= 0 {
			s.previewUntil = time.Now().Add(6 * time.Second)
		}
		if err := s.appendAt(pos, data); err != nil {
			return err
		}
		next := pos + int64(len(data))
		s.streamPos = next
		if time.Since(last) >= 300*time.Millisecond {
			s.display(nil)
			last = time.Now()
		}
		if allowPromotion && s.workerCount() > 1 && s.total-next >= 2*task.BlockSize {
			allowPromotion = false
			s.connections = 0
			used, err := s.split([]interval{{next, s.total}}, s.workerCount(), r, true)
			if err != nil {
				return err
			}
			if used {
				return promoted
			}
			s.connections = 1
		}
		return nil
	})
	if err == promoted {
		return nil
	}
	return err
}

// Bound monitoring work by cells and live workers rather than file length.
// A mixed cell is not reported as fully durable just because one block is.
const mapCells = 128

type coverageView struct {
	width, total   int64
	n              int
	written, saved [mapCells]int64
}

func (s *session) initMap() {
	if s.control == nil || s.total <= 0 || s.mapView != nil {
		return
	}
	blocks := 1 + (s.total-1)/task.BlockSize
	width := (1 + (blocks-1)/mapCells) * task.BlockSize
	v := &coverageView{width: width, total: s.total, n: int(1 + (s.total-1)/width)}
	for _, b := range s.blocks {
		v.add(b.Start(), b.End(), true)
	}
	s.mapView = v
}
func (v *coverageView) add(from, to int64, saved bool) {
	for from < to && from < v.total {
		i := from / v.width
		n := min(to-from, v.width-from%v.width, v.total-from)
		v.written[i] += n
		if saved {
			v.saved[i] += n
		}
		from += n
	}
}
func (s *session) display(live map[*flight]bool) {
	if s.control == nil {
		return
	}
	if v := s.mapView; v != nil {
		var cells [mapCells]byte
		for i := 0; i < v.n; i++ {
			switch {
			case v.written[i] > v.saved[i]:
				cells[i] = 'w'
			case v.saved[i] >= min(v.width, v.total-int64(i)*v.width):
				cells[i] = 's'
			case v.saved[i] > 0:
				cells[i] = 'p'
			default:
				cells[i] = '.'
			}
		}
		for f := range live {
			if !f.open || f.pos >= f.part.end {
				continue
			}
			for j := f.pos / v.width; j <= (f.part.end-1)/v.width && j < int64(v.n); j++ {
				cells[j] = 'a'
			}
		}
		if !s.segmented && s.streamPos < s.total && s.count < s.total {
			cells[s.streamPos/v.width] = 'a'
		}
		s.stats.Cells = string(cells[:v.n])
		s.stats.CellBytes = v.width
	}
	s.control.Store(s.stats)
}

func (s *session) fallback(reason string) {
	s.stats.Mode = reason
	s.stats.Target, s.stats.Ceiling = 1, 1
	s.control.Store(s.stats)
}

// Keep the public snapshot independent of the allocator's mutable state.
func (p *segmentPool) snapshot() {
	s := p.s
	s.stats.Mode = "segmented"
	s.stats.Mirrors = p.mirrors.count()
	s.stats.Target, s.stats.Ceiling, s.stats.Decision = p.window.target, p.window.ceiling, p.window.decision
	s.display(p.live)
}

func (p *segmentPool) reschedule(now time.Time) {
	s := p.s
	if n := s.maxConnections(); n != p.setting {
		p.setting = n
		p.window = newWindow(now, s.count, s.workerCount(), n == 0 && p.automatic)
		p.queue.workers = p.window.ceiling
	}
	if s.control != nil {
		if pos := s.control.TakePriority(); pos >= 0 && pos < s.total {
			s.previewUntil = now.Add(6 * time.Second)
			p.seek(pos)
		}
	}
	rate := s.limits.Rate()
	if p.setting == 0 && p.automatic {
		p.window.sample(now, s.count, rate, s.connections)
	}
	// Retire only excessive outstanding assignments. Never reuse a worker's
	// suffix until it has returned and its last write is accounted for.
	remaining := len(p.live)
	for f := range p.live {
		if f.retiring {
			remaining--
		}
	}
	for f := range p.live {
		if remaining <= p.window.target {
			break
		}
		if !f.retiring && !f.prefix && f.pos < f.part.end {
			f.retire()
			remaining--
		}
	}
	if p.automatic && rate == 0 && s.stats.Replaced < 3 {
		for f := range p.live {
			if !f.open || f.retiring || f.pos >= f.part.end {
				continue
			}
			if f.stalled(now, p.lastAdvance) {
				f.retire()
				s.stats.Replaced++
				break
			}
		}
	}
}

// The target can lie inside a large outstanding assignment. In that case
// cancel just its owner and move the requested block to the front *after*
// collecting the final write. A seek within the current block needs no split.
func (p *segmentPool) seek(pos int64) {
	var other *flight
	for f := range p.live {
		if pos >= f.part.start && pos < f.part.end {
			if pos/task.BlockSize > f.pos/task.BlockSize && f.pos >= task.BlockSize {
				f.seekTo = pos
				f.retire()
			}
			return
		}
		if !f.retiring && f.pos >= task.BlockSize && f.pos < f.part.end && (other == nil || f.pos > other.pos) {
			other = f
		}
	}
	if p.queue.prioritize(pos) && len(p.live) >= p.window.target && other != nil {
		other.retire()
	}
}

// Split only at a logical boundary. Never schedule the same byte twice.
func (q *segmentQueue) prioritize(pos int64) bool {
	for i, gap := range q.gaps {
		if pos < gap.start || pos >= gap.end {
			continue
		}
		start := max(gap.start, pos/task.BlockSize*task.BlockSize)
		if i == 0 && start == gap.start {
			return false
		}
		gaps := make([]interval, 0, len(q.gaps)+1)
		gaps = append(gaps, interval{start, gap.end})
		gaps = append(gaps, q.gaps[:i]...)
		if gap.start < start {
			gaps = append(gaps, interval{gap.start, start})
		}
		q.gaps = append(gaps, q.gaps[i+1:]...)
		return true
	}
	return false
}

func isRetryableRead(err error) bool {
	var problem *engine.Problem
	return errors.As(err, &problem) && problem.Issue == "network" && problem.RetryAfter == 0
}
