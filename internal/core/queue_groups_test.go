package core

import (
	"path/filepath"
	"reflect"
	"testing"

	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestQueueGroupOperationsDoNotAffectSchedulerOrLimits(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []task.Task{
		{ID: "one", Status: task.Paused, Input: task.Input{URL: "https://example.test/one", SpeedLimit: 4096, Priority: 1}},
		{ID: "two", Status: task.Paused, Input: task.Input{URL: "https://example.test/two", SpeedLimit: 2048}},
	} {
		if err := db.Save(x); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetGlobalSpeedLimit(8192); err != nil {
		t.Fatal(err)
	}
	m, err := New(db, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	before := m.List()
	g, err := m.CreateQueueGroup("Research")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SetQueueGroupMembers(g.ID, []string{"one", "two"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := m.MoveQueueGroupMember(g.ID, "two", "one"); err != nil {
		t.Fatal(err)
	}
	groups, err := m.QueueGroups()
	if err != nil || len(groups) != 1 || !reflect.DeepEqual(groups[0].Members, []string{"two", "one"}) {
		t.Fatal(groups, err)
	}
	after := m.List()
	if after.GlobalSpeedLimit != before.GlobalSpeedLimit || after.Concurrency != before.Concurrency || len(after.Queue) != len(before.Queue) {
		t.Fatal("group organizer changed scheduler settings", before, after)
	}
	for _, id := range []string{"one", "two"} {
		got, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		prev, _ := m.store.Load()
		var original task.Task
		for _, row := range prev {
			if row.ID == id {
				original = row
			}
		}
		if got.Status != original.Status || got.SpeedLimit != original.SpeedLimit || got.Priority != original.Priority {
			t.Fatalf("group operation changed task scheduling: %+v", got)
		}
	}
	if err := m.SetQueueGroupMembers(g.ID, []string{"one", "missing"}, nil); err == nil {
		t.Fatal("accepted unknown task ID")
	}
	groups, err = m.QueueGroups()
	if err != nil || !reflect.DeepEqual(groups[0].Members, []string{"two", "one"}) {
		t.Fatal("failed batch partially changed membership", groups, err)
	}
	if err := m.DeleteQueueGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get("one"); err != nil {
		t.Fatal("deleting group removed task", err)
	}
}
