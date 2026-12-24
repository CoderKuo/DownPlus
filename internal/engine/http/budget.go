package httpengine

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"downplus/internal/task"
)

const regularHostSlots = 16

type segmentWorkersKey struct{}

// HostBudget counts live responses, not sockets: HTTP/2 and HTTP/3 multiplex
// requests. A client shares one budget across tasks and redirect destinations.
type HostBudget struct {
	mu    sync.Mutex
	hosts map[string]*hostSlots
}

type hostSlots struct {
	regular, extra chan struct{}
	refs           int
}

func (b *HostBudget) acquire(ctx context.Context, host string, ranged bool) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	if b.hosts == nil {
		b.hosts = make(map[string]*hostSlots)
	}
	h := b.hosts[host]
	if h == nil {
		h = &hostSlots{
			regular: make(chan struct{}, regularHostSlots),
			extra:   make(chan struct{}, task.MaxHTTPConnections-regularHostSlots),
		}
		b.hosts[host] = h
	}
	h.refs++
	b.mu.Unlock()
	release := func() {
		b.mu.Lock()
		h.refs--
		if h.refs == 0 {
			delete(b.hosts, host)
		}
		b.mu.Unlock()
	}

	workers, _ := ctx.Value(segmentWorkersKey{}).(int)
	var extra chan struct{}
	if workers > regularHostSlots {
		extra = h.extra // only after a validated 206, never from a URL or header
	}
	// A probe can hold the original GET while waiting for another slot. Bound
	// that wait to avoid deadlock. Independent workers can safely queue until
	// a response closes or their task is cancelled, even on slow connections.
	var timeout <-chan time.Time
	if workers == 0 && ranged {
		timer := time.NewTimer(3 * time.Second)
		defer timer.Stop()
		timeout = timer.C
	}
	slot := h.regular
	select {
	case slot <- struct{}{}:
	case extra <- struct{}{}:
		slot = extra
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	case <-timeout:
		release()
		return nil, errors.New("站点并发已满")
	}
	return sync.OnceFunc(func() { <-slot; release() }), nil
}

// WithSlot releases capacity on errors, EOF and early Close (including redirects).
func (b *HostBudget) WithSlot(r *http.Request, send func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	host := strings.ToLower(strings.TrimSuffix(r.URL.Hostname(), "."))
	release, err := b.acquire(r.Context(), host, r.Header.Get("Range") != "")
	if err != nil {
		return nil, err
	}
	resp, err := send(r)
	if err != nil {
		release()
		return nil, err
	}
	resp.Body = &leasedBody{resp.Body, release}
	return resp, nil
}

type leasedBody struct {
	io.ReadCloser
	release func()
}

func (b *leasedBody) Close() error { defer b.release(); return b.ReadCloser.Close() }
func (b *leasedBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf)
	if err != nil {
		b.release()
	}
	return n, err
}
