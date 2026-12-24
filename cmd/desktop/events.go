package main

import (
	"log/slog"
	"time"

	"downplus/internal/core"
	"downplus/internal/task"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// core emits deltas from a single goroutine. Keep only the previous lifecycle
// label and active speeds; don't retain a second copy of tasks or BT manifests.
type eventStream struct {
	emitEvent func(string, any)
	log       *slog.Logger
	previous  map[string]task.Status
	rates     map[string][2]int64
}

func newEventStream(app *application.App, log *slog.Logger) *eventStream {
	return &eventStream{emitEvent: func(name string, v any) { app.Event.Emit(name, v) }, log: log, previous: make(map[string]task.Status), rates: make(map[string][2]int64)}
}
func (w *eventStream) emit(d core.Delta, visible bool) {
	for _, id := range d.Removed {
		delete(w.previous, id)
		delete(w.rates, id)
		if visible {
			w.emitEvent("task:removed", id)
		}
	}
	for _, t := range d.Tasks {
		if t.Speed != 0 || t.UploadSpeed != 0 {
			w.rates[t.ID] = [2]int64{t.Speed, t.UploadSpeed}
		} else {
			delete(w.rates, t.ID)
		}
		prev, known := w.previous[t.ID]
		w.previous[t.ID] = t.Status
		if known && prev == t.Status {
			continue
		}
		w.log.Info("task", "id", t.ID, "status", string(t.Status))
		if !visible {
			continue
		}
		event := "task:updated"
		if !known {
			event = "task:created"
		}
		w.emitEvent(event, t.ID)
		switch t.Status {
		case task.Completed:
			w.emitEvent("task:completed", t.ID)
		case task.Failed, task.NeedsAction:
			w.emitEvent("task:failed", t.ID)
		}
	}
	if !visible {
		return
	}
	var download, upload int64
	for _, r := range w.rates {
		download += r[0]
		upload += r[1]
	}
	w.emitEvent("task:progress", d)
	w.emitEvent("stats:global", map[string]int64{"timestamp": time.Now().UnixMilli(), "downloadSpeed": download, "uploadSpeed": upload})
}
