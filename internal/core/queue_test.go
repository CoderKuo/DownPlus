package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"downplus/internal/engine"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPriorityDragAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine, 10)
	m := openManagerWithEngine(t, dir, runs, nil)
	if m.List().Concurrency != 5 || m.SetConcurrency(0) == nil || m.SetConcurrency(33) == nil || m.SetDirectory(".") == nil {
		t.Fatal("invalid defaults or settings")
	}
	must(t, m.SetConcurrency(1))
	must(t, m.Create(task.Input{URL: "https://example.test/first"}))
	first := receive(t, runs)
	must(t, m.CreateBatch([]task.Input{
		{URL: "https://example.test/slow", Priority: -1},
		{URL: "https://example.test/a"},
		{URL: "https://example.test/b"},
		{URL: "https://example.test/urgent", Priority: 1},
	}))
	ids := map[string]string{}
	for _, item := range m.List().Tasks {
		ids[item.Name] = item.ID
	}
	slow, a, b, urgent := ids["slow"], ids["a"], ids["b"], ids["urgent"]
	check := func(want ...string) {
		t.Helper()
		if got := m.List().Queue; !slices.Equal(got, want) {
			t.Fatal(got, want)
		}
	}
	check(urgent, a, b, slow)
	if m.MoveBefore(a, urgent) == nil || m.SetPriority(a, 3) == nil {
		t.Fatal("invalid ordering accepted")
	}
	must(t, m.MoveBefore(b, a))
	check(urgent, b, a, slow)
	must(t, m.MoveBefore(b, ""))
	check(urgent, a, b, slow)
	must(t, m.SetPriority(slow, 1))
	check(urgent, slow, a, b)
	must(t, m.Pause(urgent))
	must(t, m.Resume(urgent))
	check(slow, urgent, a, b)
	must(t, m.Cancel(first.Task.ID))
	must(t, m.Cancel(first.Task.ID))
	stopped(t, m, first.Task.ID, task.Cancelled)
	second := receive(t, runs)
	if second.Task.ID != slow {
		t.Fatal("wrong queue head")
	}
	must(t, m.SetConcurrency(2))
	if next := receive(t, runs); next.Task.ID != urgent {
		t.Fatal("did not use additional slot")
	}
	check(a, b)
	must(t, m.SetConcurrency(1))
	close(second.done)
	stopped(t, m, slow, task.Completed)
	check(a, b)
	must(t, m.Cancel(b))
	check(a)
	must(t, m.Resume(first.Task.ID))
	check(a, first.Task.ID)
	if err := first.report(engine.Progress{Checkpoint: &task.Checkpoint{}, Downloaded: 999}); !errors.Is(err, context.Canceled) {
		t.Fatal("late worker progress accepted", err)
	}
}

func TestScheduledRestartAndTrashSafety(t *testing.T) {
	dir, out := t.TempDir(), t.TempDir()
	runs := make(heldEngine, 3)
	m := openManagerWithEngine(t, dir, runs, nil)
	must(t, m.SetConcurrency(2))
	must(t, m.SetDirectory(out))
	future := time.Now().Add(time.Hour).UnixMilli()
	must(t, m.CreateBatch([]task.Input{
		{URL: "https://example.test/plan", StartAt: future},
		{URL: "https://example.test/paused", StartPaused: true},
	}))
	var plan, paused string
	for _, x := range m.List().Tasks {
		if x.Name == "plan" && x.Status == task.Scheduled {
			plan = x.ID
		}
		if x.Name == "paused" && x.Status == task.Paused {
			paused = x.ID
		}
	}
	if plan == "" || paused == "" || len(runs) != 0 {
		t.Fatal("premature scheduling")
	}
	must(t, m.Trash(paused))
	if m.Resume(paused) == nil || m.Schedule(paused, 0) == nil || m.Schedule(plan, -1) == nil {
		t.Fatal("unsafe scheduling")
	}
	must(t, m.Close())
	m = openManagerWithEngine(t, dir, runs, nil)
	if s := m.List(); s.Directory != out || s.Concurrency != 2 {
		t.Fatal(s)
	}
	if x, err := m.Get(plan); err != nil || x.Status != task.Scheduled || x.StartAt != future {
		t.Fatal(x, err)
	}
	must(t, m.Schedule(plan, time.Now().Add(120*time.Millisecond).UnixMilli()))
	must(t, m.SetPriority(plan, 1))
	if r := receive(t, runs); r.Task.ID != plan || r.Task.Directory != out || r.Task.Priority != 1 || r.Task.StartAt != 0 {
		t.Fatal(r.Task)
	}
	must(t, m.Pause(plan))
	stopped(t, m, plan, task.Paused)
	must(t, m.Restore(paused))
	must(t, m.Schedule(paused, future))
	must(t, m.Pause(paused))
	must(t, m.Schedule(paused, 0))
	if r := receive(t, runs); r.Task.ID != paused {
		t.Fatal(r.Task)
	}
}

func TestRecoverOverdueAndInterrupted(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "downplus.db"))
	must(t, err)
	for _, x := range []task.Task{
		{ID: "overdue", Status: task.Scheduled, Input: task.Input{StartAt: 1}},
		{ID: "trash", Status: task.Scheduled, Input: task.Input{StartAt: 1}, Trashed: true},
		{ID: "interrupted", Status: task.Processing, Downloaded: 42},
		{ID: "paused", Status: task.Paused},
	} {
		x.URL = "https://example.test/" + x.ID
		x.Name = x.ID
		x.Directory = dir
		must(t, db.Save(x))
	}
	must(t, db.Close())
	runs := make(heldEngine, 4)
	m := openManagerWithEngine(t, dir, runs, nil)
	if r := receive(t, runs); r.Task.ID != "overdue" {
		t.Fatal("wrong automatic start", r.Task.ID)
	}
	if x, err := m.Get("trash"); err != nil || !x.Trashed || x.Status != task.Paused {
		t.Fatal(x, err)
	}
	if x, err := m.Get("interrupted"); err != nil || x.Status != task.Paused || !x.Checkpoint.Interrupted || x.Downloaded != 42 {
		t.Fatal(x, err)
	}
	if x, err := m.Get("paused"); err != nil || x.Checkpoint.Interrupted || x.Status != task.Paused {
		t.Fatal(x, err)
	}
}

type cleanupEngine struct {
	heldEngine
	called  chan task.Task
	release chan struct{}
}

func (e cleanupEngine) Cleanup(x task.Task) error {
	e.called <- x
	<-e.release
	return nil
}

func TestCleanupAfterDurableCompletionDoesNotHoldManagerLock(t *testing.T) {
	e := cleanupEngine{make(heldEngine), make(chan task.Task, 1), make(chan struct{})}
	m := openManagerWithEngine(t, t.TempDir(), e, nil)
	defer close(e.release)
	must(t, m.SetConcurrency(1))
	must(t, m.CreateBatch([]task.Input{{URL: "https://example.test/one"}, {URL: "https://example.test/two"}}))
	first := receive(t, e.heldEngine)
	close(first.done)
	x := receive(t, e.called)
	if x.ID != first.Task.ID || x.Status != task.Completed {
		t.Fatal(x)
	}
	rows, err := m.store.Load()
	must(t, err)
	if !slices.ContainsFunc(rows, func(row task.Task) bool {
		return row.ID == x.ID && row.Status == task.Completed && row.Revision == x.Revision
	}) {
		t.Fatal("cleanup called before durable completion")
	}
	second := receive(t, e.heldEngine)
	if second.Task.ID == x.ID {
		t.Fatal("restarted the same job")
	}
	errs := make(chan error, 1)
	go func() { errs <- m.Pause(second.Task.ID) }()
	must(t, receive(t, errs))
	stopped(t, m, second.Task.ID, task.Paused)
}

func TestFinishSeedingOnlyAfterPublication(t *testing.T) {
	runs := make(heldEngine)
	m := openManagerWithEngine(t, t.TempDir(), runs, nil)
	must(t, m.Create(task.Input{URL: "magnet:?xt=urn:btih:0123456789012345678901234567890123456789", Seed: true}))
	r := receive(t, runs)
	id := r.Task.ID
	if m.FinishSeeding(id) == nil {
		t.Fatal("cannot finish before publication")
	}
	must(t, r.report(engine.Progress{Status: task.Seeding, Downloaded: 42, Total: 42}))
	if m.FinishSeeding(id) == nil {
		t.Fatal("cannot finish on live bytes alone")
	}
	must(t, r.report(engine.Progress{Checkpoint: &task.Checkpoint{Sealed: true, BTPieces: []byte{1}}, Downloaded: 42, Total: 42, Uploaded: 19}))
	must(t, m.FinishSeeding(id))
	x := stopped(t, m, id, task.Completed)
	if x.Seed || x.Uploaded != 19 || !x.Checkpoint.Sealed {
		t.Fatal(x)
	}
	if m.FinishSeeding(id) == nil {
		t.Fatal("already stopped")
	}
}
