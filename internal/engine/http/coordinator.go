package httpengine

import (
	"context"
	"errors"
	"time"
)

// One flight owns exactly one half-open byte interval. Assignment, progress,
// retirement and checkpoint commits share the pool lock, never network I/O.
type flight struct {
	part                   interval
	pos                    int64
	seekTo                 int64
	open, prefix, retiring bool
	cancel                 context.CancelFunc
	advanced               time.Time
	err                    error
}

func (f *flight) retire() { f.retiring = true; f.cancel() }
func (f *flight) stalled(now, other time.Time) bool {
	idle := now.Sub(f.advanced)
	return idle >= 25*time.Second || idle >= 10*time.Second && !other.IsZero() && now.Sub(other) < 2*time.Second
}
func (p *segmentPool) launch(part interval, r *response, prefix bool) {
	ctx, cancel := context.WithCancel(context.WithValue(p.ctx, segmentWorkersKey{}, p.window.target))
	f := &flight{part: part, pos: part.start, cancel: cancel, prefix: prefix}
	p.live[f] = true
	go func() {
		defer cancel()
		f.err = p.download(ctx, f, r)
		p.done <- f
	}()
}
func (p *segmentPool) download(ctx context.Context, f *flight, r *response) error {
	if r == nil {
		var err error
		r, err = p.request(ctx, f.part)
		if err != nil {
			return err
		}
	}
	defer r.Close()
	stop := context.AfterFunc(ctx, r.cancel)
	defer stop()
	p.mu.Lock()
	if ctx.Err() != nil {
		p.mu.Unlock()
		return ctx.Err()
	}
	f.open = true
	f.advanced = time.Now()
	err := p.s.progress(p.s.connections + 1)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return transfer(ctx, r, f.part, f.prefix, func(pos int64, b []byte) error {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if pos != f.pos {
			return badRange()
		}
		if err := p.s.appendAt(pos, b); err != nil {
			return err
		}
		f.pos += int64(len(b))
		f.advanced = time.Now()
		p.lastAdvance = f.advanced
		return nil
	})
}
func (p *segmentPool) collect(f *flight) {
	delete(p.live, f)
	if f.open {
		p.s.connections--
	}
	if p.ctx.Err() != nil {
		return
	}
	if f.err != nil {
		// Do not mask validator, authorization, disk or malformed response
		// errors. A cancellation may surface as a transport read error.
		if !f.retiring || (!errors.Is(f.err, context.Canceled) && !(f.open && isRetryableRead(f.err))) {
			p.cancel(f.err)
			return
		}
		if f.pos < f.part.end {
			p.queue.gaps = append(p.queue.gaps, interval{f.pos, f.part.end})
			if f.seekTo > 0 {
				p.queue.prioritize(f.seekTo)
			}
		}
	}
	if f.open {
		if err := p.s.progress(p.s.connections); err != nil {
			p.cancel(err)
		}
	}
}
func (p *segmentPool) run(first, second interval, initial, ranged *response) error {
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	p.mu.Lock()
	if initial != nil {
		p.launch(first, initial, true)
		p.launch(second, ranged, false)
	} else {
		p.launch(first, ranged, false)
		p.launch(second, nil, false)
	}
	for {
		if p.ctx.Err() == nil {
			p.reschedule(time.Now())
			for len(p.live) < p.window.target {
				part, ok := p.queue.next()
				if !ok {
					break
				}
				p.launch(part, nil, false)
			}
		}
		p.snapshot()
		active := len(p.live)
		p.mu.Unlock()
		if active == 0 {
			return context.Cause(p.ctx)
		}
		var f *flight
		if p.ctx.Err() != nil {
			f = <-p.done
		} else {
			select {
			case f = <-p.done:
			case <-p.ctx.Done():
			case <-p.s.control.Changed():
			case <-ticker.C:
			}
		}
		p.mu.Lock()
		if f != nil {
			p.collect(f)
		}
	}
}
