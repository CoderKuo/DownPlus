package control

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"downplus/internal/control/protocol"
	"downplus/internal/core"
)

// Events is a bounded fan-out. Slow subscribers miss a sequence and refresh
// from a snapshot instead of blocking the scheduler or buffering an event log.
type Events struct {
	mu      sync.Mutex
	clients map[chan protocol.State]struct{}
}

func (e *Events) Publish(d core.Delta) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.clients) == 0 {
		return
	}
	state := protocol.State{Sequence: d.Sequence, GlobalSpeedLimit: d.GlobalSpeedLimit, Tasks: views(d.Tasks), Removed: d.Removed}
	for ch := range e.clients {
		select {
		case ch <- state:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- state
		}
	}
}

func (e *Events) subscribe() (chan protocol.State, func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.clients) >= 8 {
		return nil, nil
	}
	if e.clients == nil {
		e.clients = make(map[chan protocol.State]struct{})
	}
	ch := make(chan protocol.State, 1)
	e.clients[ch] = struct{}{}
	return ch, func() { e.mu.Lock(); delete(e.clients, ch); e.mu.Unlock() }
}

func (a *API) stream(w http.ResponseWriter, ctx context.Context) {
	ch, unsubscribe := a.events.subscribe()
	if ch == nil {
		fail(w, http.StatusTooManyRequests)
		return
	}
	defer unsubscribe()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Accel-Buffering", "no")
	control := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	write := func(state *protocol.State) bool {
		if err := control.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
			return false
		}
		if state == nil {
			if _, err := w.Write([]byte("\n")); err != nil {
				return false
			}
		} else if err := enc.Encode(state); err != nil {
			return false
		}
		if control.Flush() != nil {
			return false
		}
		return control.SetWriteDeadline(time.Time{}) == nil
	}
	state := a.snapshot()
	if !write(&state) {
		return
	}
	sequence := state.Sequence
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if !write(nil) {
				return
			}
		case d := <-ch:
			if d.Sequence <= sequence {
				continue
			}
			if d.Sequence != sequence+1 {
				d = a.snapshot()
			}
			if !write(&d) {
				return
			}
			sequence = d.Sequence
		}
	}
}
