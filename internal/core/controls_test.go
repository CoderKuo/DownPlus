package core

import (
	"testing"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func TestConnectionEditKeepsAttemptAndPersists(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine, 2)
	m := openManagerWithEngine(t, dir, runs, nil)
	if err := m.Create(task.Input{URL: "https://example.test/file", MaxConnections: 8}); err != nil {
		t.Fatal(err)
	}
	r := receive(t, runs)
	id := r.Task.ID
	if r.Control == nil || r.Control.Maximum() != 8 {
		t.Fatal("missing control")
	}
	if err := r.report(engine.Progress{Status: task.Downloading, Downloaded: 120, Total: 1024, Speed: 41, Connections: 2}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{64, 1, 0, 32} {
		if err := m.SetMaxConnections(id, n); err != nil {
			t.Fatal(err)
		}
		v, err := m.Get(id)
		if err != nil || v.Status != task.Downloading || v.Downloaded != 120 || v.MaxConnections != n || r.Control.Maximum() != n || len(runs) != 0 {
			t.Fatalf("live state reset: %+v %v", v, err)
		}
	}
	for _, n := range []int{-1, 65} {
		if m.SetMaxConnections(id, n) == nil || r.Control.Maximum() != 32 {
			t.Fatal("invalid edit", n)
		}
	}
	stored, err := m.store.Load()
	if err != nil || len(stored) != 1 || stored[0].Downloaded != 0 {
		t.Fatalf("persisted unsynced data: %v %v", stored, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManagerWithEngine(t, dir, runs, nil)
	v, err := m.Get(id)
	if err != nil || v.MaxConnections != 32 || v.Downloaded != 0 {
		t.Fatal("lost persisted limit", v, err)
	}
}

func TestScheduledLimitPreservesRegularRate(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine, 1)
	m := openManagerWithEngine(t, dir, runs, nil)
	if err := m.SetGlobalSpeedLimit(4096); err != nil {
		t.Fatal(err)
	}
	if err := m.SetScheduledLimit(1024, true); err != nil {
		t.Fatal(err)
	}
	if err := m.SetGlobalSpeedLimit(2048); err != nil {
		t.Fatal(err)
	}
	if m.List().GlobalSpeedLimit != 1024 || m.RegularSpeedLimit() != 2048 {
		t.Fatal("manual edit removed overlay")
	}
	if err := m.SetScheduledLimit(0, false); err != nil || m.List().GlobalSpeedLimit != 2048 {
		t.Fatal("restore", err)
	}
	if err := m.SetScheduledLimit(0, true); err != nil || m.List().GlobalSpeedLimit != 0 {
		t.Fatal("unlimited period", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManagerWithEngine(t, dir, runs, nil)
	if m.List().GlobalSpeedLimit != 2048 {
		t.Fatal("overlay overwrote saved limit")
	}
}
