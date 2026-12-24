package main

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"downplus/internal/aftercare"
	"downplus/internal/core"
	"downplus/internal/task"
)

type aftercareTasks []task.Task

func (q *aftercareTasks) List() core.Snapshot { return core.Snapshot{Tasks: *q} }
func (q *aftercareTasks) Get(id string) (task.Task, error) {
	for _, t := range *q {
		if t.ID == id {
			return t, nil
		}
	}
	return task.Task{}, errors.New("missing")
}

// No desktop, shell, process launcher, wall-clock timers or power service in
// these tests. Only the worker decision and the bridge methods are exercised.
func mockAftercare(t *testing.T, q *aftercareTasks) (*TaskService, *[]string) {
	a := newAftercare(t.Context(), q, filepath.Join(t.TempDir(), "marker"), "")
	calls := []string{}
	a.show = func() { calls = append(calls, "show") }
	a.perform = func(_ context.Context, action, id string) error { calls = append(calls, action+":"+id); return nil }
	a.extract = func(_ context.Context, _, name, _ string) error { calls = append(calls, name); return nil }
	return &TaskService{aftercare: a}, &calls
}

func TestAftercareOptInAndRestart(t *testing.T) {
	q := aftercareTasks{{ID: "old", Status: task.Completed, Input: task.Input{Name: "old.zip"}}, {ID: "trash", Status: task.Completed, Trashed: true}}
	s, calls := mockAftercare(t, &q)
	if view := s.AftercareStatus(0); view.AutoExtract || view.Action != "" {
		t.Fatal(view)
	}
	if _, err := s.SetAutoExtract(true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArmAftercare("shutdown", true); err != nil {
		t.Fatal(err)
	}
	q[0].Name, q[1].Trashed = "renamed.zip", false
	a := s.aftercare
	a.step(time.Now())
	if len(*calls) != 0 || a.view.Deadline != 0 {
		t.Fatal("processed history")
	}
	q = append(q, task.Task{ID: "fresh", Status: task.Completed, Input: task.Input{Name: "new.zip"}})
	if !a.step(time.Now()) || a.view.Result != "extracted" || a.view.Deadline != 0 {
		t.Fatal(a.view)
	}
	a.step(time.Now())
	if len(*calls) != 2 || (*calls)[0] != "new.zip" || (*calls)[1] != "show" {
		t.Fatal(*calls)
	}
	reopened := newAftercare(t.Context(), &q, a.path, "")
	if !reopened.view.AutoExtract || reopened.view.Action != "" || reopened.view.Deadline != 0 {
		t.Fatal(reopened.view)
	}
	reopened.extract = a.extract
	reopened.step(time.Now())
	if len(*calls) != 2 {
		t.Fatal("replayed on restart")
	}
	if _, err := s.SetAutoExtract(false); err != nil {
		t.Fatal(err)
	}
	if newAftercare(t.Context(), &q, a.path, "").view.AutoExtract {
		t.Fatal("did not persist disable")
	}
}

func TestAftercareActionOnce(t *testing.T) {
	for _, action := range []string{"folder", "quit", "hibernate", "shutdown"} {
		t.Run(action, func(t *testing.T) {
			q := aftercareTasks{{ID: "a", Status: task.Paused}, {ID: "b", Status: task.Scheduled}}
			s, calls := mockAftercare(t, &q)
			if action != "folder" {
				if _, err := s.ArmAftercare(action, false); err == nil {
					t.Fatal("no confirmation")
				}
			}
			if _, err := s.ArmAftercare("shell", true); err == nil {
				t.Fatal("unknown action")
			}
			if _, err := s.ArmAftercare(action, action != "folder"); err != nil {
				t.Fatal(err)
			}
			a, now := s.aftercare, time.Now()
			q[1].Status = task.Completed
			a.step(now)
			if a.view.Deadline != 0 {
				t.Fatal("ran while paused")
			}
			q[0].Status = task.Completed
			a.step(now)
			if a.view.Deadline != now.Add(countdown).UnixMilli() || len(*calls) != 1 {
				t.Fatal(a.view)
			}
			for i := time.Second; i < countdown; i += time.Second {
				a.visible = now.Add(i)
				a.step(now.Add(i))
			}
			if len(*calls) != 1 {
				t.Fatal("ran early")
			}
			a.step(now.Add(countdown))
			a.step(now.Add(countdown * 2))
			if len(*calls) != 2 || (*calls)[1] != action+":a" || a.view.Action != "" || a.view.Outcome != "submitted" {
				t.Fatalf("%v %+v", *calls, a.view)
			}
		})
	}
}

func TestAftercareCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "close", "hidden", "transient", "removed", "paused", "failed", "seeding", "retry_wait"} {
		t.Run(mode, func(t *testing.T) {
			q := aftercareTasks{{ID: "a", Status: task.Downloading}}
			s, calls := mockAftercare(t, &q)
			a, now := s.aftercare, time.Now()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			a.ctx = ctx
			if _, err := s.ArmAftercare("shutdown", true); err != nil {
				t.Fatal(err)
			}
			q[0].Status = task.Completed
			a.step(now)
			if a.view.Deadline == 0 {
				t.Fatal("missing countdown")
			}
			a.visible = now.Add(countdown)
			switch mode {
			case "cancel":
				s.CancelAftercare()
			case "close":
				cancel()
			case "hidden":
				a.visible = now
			case "transient":
				a.mu.Lock()
				for range 32 {
					s.aftercareProgress(core.Delta{Tasks: []task.Task{{ID: "new", Status: task.Downloading}}})
				}
				a.mu.Unlock()
			case "removed":
				q = nil
			default:
				q = append(q, task.Task{ID: "more", Status: task.Status(mode)})
			}
			a.step(now.Add(countdown))
			if len(*calls) != 1 || (mode != "close" && a.view.Action != "") {
				t.Fatalf("%v %+v", *calls, a.view)
			}
		})
	}
}

func TestAftercareOSFailureConsumesAuthorization(t *testing.T) {
	var q aftercareTasks
	s, _ := mockAftercare(t, &q)
	a := s.aftercare
	calls := 0
	a.perform = func(context.Context, string, string) error { calls++; return errors.New("not supported") }
	if _, err := s.ArmAftercare("hibernate", true); err != nil {
		t.Fatal(err)
	}
	q = append(q, task.Task{ID: "first", Status: task.Completed})
	a.step(time.Now())
	a.visible = a.due
	a.step(a.due)
	q = append(q, task.Task{ID: "second", Status: task.Completed})
	a.step(time.Now())
	if calls != 1 || a.view.Outcome != "failed" || a.view.Action != "" || a.view.Deadline != 0 {
		t.Fatalf("%d, %+v", calls, a.view)
	}
}

func TestAftercareWorkerLifecycle(t *testing.T) {
	var q aftercareTasks
	s, _ := mockAftercare(t, &q)
	a := s.aftercare
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.ctx = ctx
	shown := make(chan struct{}, 1)
	a.show = func() { shown <- struct{}{} }
	a.perform = func(context.Context, string, string) error { t.Error("dispatched during shutdown"); return nil }
	if _, err := s.ArmAftercare("quit", true); err != nil {
		t.Fatal(err)
	}
	q = append(q, task.Task{ID: "finished", Status: task.Completed})
	done := make(chan struct{})
	go func() { defer close(done); a.run() }()
	s.aftercareProgress(core.Delta{Tasks: q})
	select {
	case <-shown:
	case <-time.After(2 * time.Second):
		t.Fatal("completion did not wake worker")
	}
	view := s.AftercareStatus(0)
	if view.Deadline == 0 {
		t.Fatal(view)
	}
	s.AftercareStatus(view.Deadline)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown blocked behind countdown")
	}
}

func TestAftercareCancelExtraction(t *testing.T) {
	var q aftercareTasks
	s, calls := mockAftercare(t, &q)
	if _, err := s.SetAutoExtract(true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArmAftercare("hibernate", true); err != nil {
		t.Fatal(err)
	}
	a := s.aftercare
	a.extract = func(ctx context.Context, _, _, _ string) error {
		if _, err := s.SetAutoExtract(false); err != nil {
			t.Fatal(err)
		}
		if ctx.Err() == nil {
			t.Fatal("active extraction not cancelled")
		}
		return ctx.Err()
	}
	q = append(q, task.Task{ID: "new", Status: task.Completed, Input: task.Input{Name: "book.zip"}})
	for a.step(time.Now()) {
	}
	if a.view.Result != "cancelled" || a.view.Action != "" || a.view.AutoExtract || len(*calls) != 0 {
		t.Fatal(a.view)
	}
}

func TestAftercareExtractionFailureStopsAction(t *testing.T) {
	var q aftercareTasks
	s, calls := mockAftercare(t, &q)
	if _, err := s.SetAutoExtract(true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ArmAftercare("quit", true); err != nil {
		t.Fatal(err)
	}
	a := s.aftercare
	a.extract = func(context.Context, string, string, string) error { return aftercare.ErrMissing }
	q = append(q, task.Task{ID: "new", Status: task.Completed, Input: task.Input{Name: "book.rar"}})
	for a.step(time.Now()) {
	}
	if a.view.Result != "missing" || a.view.Action != "" || a.view.Outcome != "interrupted" || len(*calls) != 0 {
		t.Fatal(a.view)
	}
}
