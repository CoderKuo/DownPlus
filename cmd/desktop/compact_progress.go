package main

import (
	"sync"

	"downplus/internal/core"
	"downplus/internal/task"
)

// Aggregates are display values, not persisted counters. Sum as JS numbers so
// even multiple int64-sized downloads cannot wrap the total negative.
type FloatingSummary struct {
	Style      *FloatingStyle `json:"style,omitempty"`
	Locale     string         `json:"locale"`
	Active     int            `json:"active"`
	Seeding    int            `json:"seeding"`
	Speed      float64        `json:"speed"`
	Upload     float64        `json:"upload"`
	Downloaded float64        `json:"downloaded"`
	Total      float64        `json:"total"` // -1 when any active download has an unknown size
}

type compactTransfer struct {
	downloaded, total, speed, upload int64
	seeding                          bool
}

type compactTransfers map[string]compactTransfer

func (a compactTransfers) apply(tasks []task.Task) {
	for i := range tasks {
		t := &tasks[i]
		if t.Trashed {
			delete(a, t.ID)
			continue
		}
		v := compactTransfer{downloaded: max(0, t.Downloaded), total: t.Total}
		switch t.Status {
		case task.Downloading:
			v.speed, v.upload = max(0, t.Speed), max(0, t.UploadSpeed)
		case task.Seeding:
			v.seeding, v.upload = true, max(0, t.UploadSpeed)
		case task.Connecting, task.Verifying, task.Pausing, task.Processing:
			// Same group as the main window; don't reuse a stale speed.
		default:
			delete(a, t.ID)
			continue
		}
		a[t.ID] = v
	}
}

func (a compactTransfers) summary() FloatingSummary {
	var out FloatingSummary
	for _, v := range a {
		out.Upload += float64(v.upload)
		if v.seeding {
			out.Seeding++
			continue
		}
		out.Active++
		out.Speed += float64(v.speed)
		if v.total < 0 {
			out.Total = -1
			out.Downloaded += float64(v.downloaded)
		} else {
			if out.Total >= 0 {
				out.Total += float64(v.total)
			}
			out.Downloaded += float64(min(v.downloaded, v.total))
		}
	}
	return out
}

type compactMeters struct {
	mu       sync.Mutex
	sequence int64
	active   compactTransfers
}

// Invoked before the main window's visibility gate. No UI calls, task URLs,
// manifests, or history: until the first poll we only remember the sequence.
func (c *compactState) progress(d core.Delta) {
	m := &c.meters
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.Sequence <= m.sequence {
		return
	}
	if d.Sequence != m.sequence+1 {
		m.active = nil // refresh from core on the next poll
	}
	m.sequence = d.Sequence
	if m.active != nil {
		m.active.apply(d.Tasks)
		for _, id := range d.Removed {
			delete(m.active, id)
		}
	}
}

func (m *compactMeters) read(list func() core.Snapshot) FloatingSummary {
	m.mu.Lock()
	if m.active != nil {
		defer m.mu.Unlock()
		return m.active.summary()
	}
	m.mu.Unlock()

	// Bootstrap once, outside the event lock. If a newer delta arrived during
	// the read, don't cache a stale baseline; the next tick can try again.
	snap := list()
	a := make(compactTransfers)
	a.apply(snap.Tasks)
	m.mu.Lock()
	defer m.mu.Unlock()
	if snap.Sequence >= m.sequence && m.active == nil {
		m.active, m.sequence = a, snap.Sequence
	}
	return a.summary()
}

func (s *TaskService) FloatingStats() (FloatingSummary, error) {
	if s.manager == nil || s.shell == nil || s.shell.ctx.Err() != nil || s.compact.closing.Load() {
		return FloatingSummary{}, errCompactUnavailable
	}
	out := s.compact.meters.read(s.manager.List)
	out.Locale = s.shell.current().Locale
	if s.compact.panel.Load() != nil {
		out.Style = s.compact.style.Load()
	}
	return out, nil
}
