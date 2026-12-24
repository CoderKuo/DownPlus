package core

import (
	"context"
	"testing"

	"downplus/internal/task"
)

func TestValidateMirrorAtRevisionDoesNotAdoptOrQueue(t *testing.T) {
	runs := make(heldEngine)
	m := openManagerWithEngine(t, t.TempDir(), runs, nil)
	in := task.Input{URL: "https://example.test/original", Mirrors: []string{"https://example.test/mirror"}}
	must(t, m.Create(in))
	r := receive(t, runs)
	id, revision := r.Task.ID, r.Task.Revision
	if err := m.ValidateMirrorAtRevision(id, in.Mirrors[0], revision-1); err == nil {
		t.Fatal("accepted stale revision")
	}
	if err := m.ValidateMirrorAtRevision(id, "https://example.test/not-configured", revision); err == nil {
		t.Fatal("accepted unconfigured mirror")
	}
	if err := m.ValidateMirrorAtRevision(id, in.Mirrors[0], revision); err != nil {
		t.Fatal(err)
	}
	current, err := m.Get(id)
	must(t, err)
	if current.URL != in.URL || current.Revision != revision {
		t.Fatal("validation mutated task", current)
	}
	r.done <- context.Canceled
}
