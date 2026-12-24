// Package limiter meters response bytes across all HTTP requests belonging to
// a task and all tasks belonging to a manager. A zero rate is unlimited.
package limiter

import (
	"context"
	"math"
	"sync"
	"time"
)

type Bucket struct {
	mu      sync.Mutex
	rate    int64
	credit  float64
	last    time.Time
	changed chan struct{}
}

func New(bytesPerSecond int64) *Bucket {
	return &Bucket{rate: bytesPerSecond, last: time.Now(), changed: make(chan struct{})}
}

// Set wakes all throttled reads, including those waiting at a very low rate.
func (b *Bucket) Set(bytesPerSecond int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.rate == bytesPerSecond {
		return
	}
	b.rate = bytesPerSecond
	b.credit = 0
	b.last = time.Now()
	close(b.changed)
	b.changed = make(chan struct{})
}

// Pair always locks global before task. Neither allowance is consumed until
// both are available; a slow task cannot reserve future global bandwidth.
type Pair struct{ Global, Task *Bucket }

// Rate is for scheduling hints only. Take remains the authority on byte limits.
func (p Pair) Rate() int64 {
	var cap int64
	for _, b := range [2]*Bucket{p.Global, p.Task} {
		if b == nil {
			continue
		}
		b.mu.Lock()
		rate := b.rate
		b.mu.Unlock()
		if rate > 0 && (cap == 0 || rate < cap) {
			cap = rate
		}
	}
	return cap
}

func (p Pair) acquire(maxBytes int) (int, time.Duration, <-chan struct{}, <-chan struct{}) {
	var globalChanged, taskChanged <-chan struct{}
	if p.Global != nil {
		p.Global.mu.Lock()
		defer p.Global.mu.Unlock()
		globalChanged = p.Global.changed
	}
	if p.Task != nil && p.Task != p.Global {
		p.Task.mu.Lock()
		defer p.Task.mu.Unlock()
		taskChanged = p.Task.changed
	}
	now := time.Now()
	buckets := [2]*Bucket{p.Global, p.Task}
	if p.Global == p.Task {
		buckets[1] = nil
	}
	need := float64(maxBytes)
	available := need
	for _, b := range buckets {
		if b == nil || b.rate <= 0 {
			continue
		}
		rate := float64(b.rate)
		// Allow at most 100 ms of accumulated bandwidth. Even a newly
		// started 8-way download shares one burst, not eight of them.
		b.credit = min(max(1, rate/10), b.credit+rate*now.Sub(b.last).Seconds())
		b.last = now
		need = min(need, max(1, math.Floor(rate/40)))
		available = min(available, math.Floor(b.credit))
	}
	var wait time.Duration
	for _, b := range buckets {
		if b == nil || b.rate <= 0 {
			continue
		}
		if available >= need {
			b.credit -= available
		} else if b.credit < need {
			wait = max(wait, time.Duration(math.Ceil((need-b.credit)*float64(time.Second)/float64(b.rate))))
		}
	}
	if wait > 0 {
		return 0, wait, globalChanged, taskChanged
	}
	return int(available), 0, nil, nil
}

// Take authorizes a bounded read, without running the network inactivity
// timeout while the user has intentionally throttled the task.
func (p Pair) Take(ctx context.Context, maxBytes int) (int, error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		n, wait, g, t := p.acquire(maxBytes)
		if wait == 0 {
			return n, nil
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0, ctx.Err()
		case <-g:
		case <-t:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// Refund gives back unused credit on short reads. The next refill caps credit.
func (p Pair) Refund(unused int) {
	if unused <= 0 {
		return
	}
	for i, b := range [2]*Bucket{p.Global, p.Task} {
		if b == nil || (i == 1 && p.Global == p.Task) {
			continue
		}
		b.mu.Lock()
		if b.rate > 0 {
			b.credit += float64(unused)
		}
		b.mu.Unlock()
	}
}
