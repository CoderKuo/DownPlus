package main

import (
	"os"
	"path/filepath"
	"testing"

	"downplus/internal/core"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestAnalyzeDownloadSpace(t *testing.T) {
	store, err := storage.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	dir, other := t.TempDir(), t.TempDir()
	manager, err := core.New(store, nil, dir, nil)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	defer manager.Close()
	s := &TaskService{manager: manager}
	if err := manager.Create(task.Input{URL: "https://example.org/sample.txt", Directory: other, StartPaused: true}); err != nil {
		t.Fatal(err)
	}
	id := manager.List().Tasks[0].ID
	if err := os.WriteFile(filepath.Join(other, "extra.txt"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if r, err := s.AnalyzeDownloadSpace(t.Context(), ""); err != nil || r.Directory != dir || len(r.Largest) != 0 {
		t.Fatal(r, err)
	}
	if r, err := s.AnalyzeDownloadSpace(t.Context(), id); err != nil || r.Directory != other || len(r.Largest) == 0 {
		t.Fatal(r, err)
	}
	if _, err := s.AnalyzeDownloadSpace(t.Context(), other); err == nil {
		t.Fatal("accepted a raw path")
	}
}
