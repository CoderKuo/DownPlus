package storage

import (
	"path/filepath"
	"testing"

	"downplus/internal/task"
)

func TestQueueGroupsPersistOrderAndRollbackInvalidBatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "groups.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InsertBatch([]task.Task{{ID: "a"}, {ID: "b"}, {ID: "c"}}); err != nil {
		t.Fatal(err)
	}
	g, err := s.CreateQueueGroup("  Later  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetQueueGroupMembers(g.ID, []string{"a", "b"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.MoveQueueGroupMember(g.ID, "b", "a"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetQueueGroupMembers(g.ID, []string{"c", "absent"}, []string{"a"}); err == nil {
		t.Fatal("invalid batch accepted")
	}
	groups, err := s.QueueGroups()
	if err != nil || len(groups) != 1 || groups[0].Name != "Later" || len(groups[0].Members) != 2 || groups[0].Members[0] != "b" || groups[0].Members[1] != "a" {
		t.Fatal(groups, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	groups, err = s.QueueGroups()
	if err != nil || len(groups) != 1 || len(groups[0].Members) != 2 || groups[0].Members[0] != "b" {
		t.Fatal(groups, err)
	}
	if err := s.DeleteQueueGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	rows, err := s.Load()
	if err != nil || len(rows) != 3 {
		t.Fatal("deleting a group must preserve tasks", rows, err)
	}
}
