package main

import (
	"context"
	"errors"
	"time"

	"downplus/internal/aftercare"
	"downplus/internal/task"
)

func (a *aftercareState) run() {
	for {
		var tick <-chan time.Time
		if a.counting.Load() {
			tick = time.After(time.Second)
		}
		select {
		case <-a.ctx.Done():
			return
		case <-a.wake:
		case <-tick:
		}
		for a.enabled.Load() && a.step(time.Now()) {
		}
	}
}

// Serialized worker. Finish extraction first, then re-read the queue; an
// extraction error must not close the application before the user can see it.
func (a *aftercareState) step(now time.Time) bool {
	a.mu.Lock()
	if a.ctx.Err() != nil {
		a.mu.Unlock()
		return false
	}
	if a.counting.Load() {
		if a.guard != a.activity.Load() || now.Sub(a.visible) > visibilityGrace {
			a.disarm("interrupted")
		} else if now.Before(a.due) {
			a.mu.Unlock()
			return false
		}
	}
	guard := a.activity.Load()
	tasks := a.queue.List().Tasks
	// Claim matching downloads before either worker can extract an archive.
	// Defer queue-complete actions until the serialized workflow drains.
	w := a.workflow
	if w != nil {
		w.mu.Lock()
		w.collect(tasks)
		if w.active != nil || len(w.pending) != 0 {
			w.signal()
			w.mu.Unlock()
			a.mu.Unlock()
			return false
		}
	}
	allDone, fresh, targetPresent := true, "", false
	var archives []string
	for _, t := range tasks {
		if t.Trashed {
			continue
		}
		if t.Status != task.Completed {
			allDone = false
			continue
		}
		if t.ID == a.target {
			targetPresent = true
		}
		if a.view.Action != "" && !a.completed[t.ID] {
			fresh = t.ID
		}
		if a.view.AutoExtract && !a.extracted[t.ID] && (w == nil || !w.claimed[t.ID]) && aftercare.Supported(t.Name) && t.BT == nil {
			archives = append(archives, t.ID)
		}
	}
	if w != nil {
		w.mu.Unlock()
	}
	if a.counting.Load() && (!targetPresent || !allDone || fresh != "" || a.guard != a.activity.Load()) {
		a.disarm("interrupted")
	}
	if a.view.AutoExtract {
		a.extracted = completedIDs(tasks)
	}
	if len(archives) > 0 {
		ctx := a.autoCtx
		a.mu.Unlock()
		for _, id := range archives {
			if ctx.Err() != nil {
				break
			}
			a.unpack(ctx, id)
		}
		return true
	}
	if a.counting.Load() {
		// Consume the authorization once, even on an OS error. Check again at
		// dispatch, not merely when the last task first appeared complete.
		action, id := a.view.Action, a.target
		a.disarm("running")
		generation := a.generation
		a.mu.Unlock()
		outcome := "interrupted"
		if a.ctx.Err() == nil && guard == a.activity.Load() {
			outcome = "submitted"
			if err := a.perform(a.ctx, action, id); err != nil {
				outcome = "failed"
			}
		}
		a.mu.Lock()
		if generation == a.generation && a.view.Action == "" {
			a.view.Outcome = outcome
		}
		a.mu.Unlock()
		return false
	}
	if a.view.Action != "" {
		a.completed = completedIDs(tasks)
		if allDone && fresh != "" && guard == a.activity.Load() {
			a.guard, a.target, a.due, a.visible = guard, fresh, now.Add(countdown), now
			a.view.Deadline = a.due.UnixMilli()
			a.counting.Store(true)
			a.mu.Unlock()
			a.show()
			return false
		}
	}
	a.mu.Unlock()
	return false
}

// Look up each task again after waiting for earlier archives. Keep I/O outside
// the state lock, so turning off extraction can cancel an in-flight decoder.
func (a *aftercareState) unpack(ctx context.Context, id string) {
	t, err := a.queue.Get(id)
	if err != nil || t.Trashed || t.Status != task.Completed || !aftercare.Supported(t.Name) || t.BT != nil {
		return
	}
	a.mu.Lock()
	if ctx.Err() != nil {
		a.mu.Unlock()
		return
	}
	a.view.Archive, a.view.Result = t.Name, "extracting"
	a.mu.Unlock()
	err = a.extract(ctx, t.Directory, t.Name, a.tool)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	a.view.Result = archiveResult(err)
	if err != nil && a.view.Action != "" {
		a.disarm("interrupted")
	}
}

func archiveResult(err error) string {
	switch {
	case err == nil:
		return "extracted"
	case errors.Is(err, aftercare.ErrMissing):
		return "missing"
	case errors.Is(err, aftercare.ErrLimit):
		return "limit"
	case errors.Is(err, aftercare.ErrConflict):
		return "conflict"
	case errors.Is(err, aftercare.ErrUnsafe):
		return "unsafe"
	default:
		return "failed"
	}
}
