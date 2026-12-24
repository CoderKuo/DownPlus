package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/core"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func TestReaderBridge(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "reader.db"))
	if err != nil {
		t.Fatal(err)
	}
	record, err := task.New(task.Input{Name: "notes.txt", URL: "https://example.invalid/private", Directory: dir})
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("<img src=x>")
	if err := os.WriteFile(record.Path(), data, 0600); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(record.Path())
	if err != nil {
		t.Fatal(err)
	}
	record.Status, record.Total, record.Downloaded = task.Completed, st.Size(), st.Size()
	record.Checkpoint = task.Checkpoint{Sealed: true, ModTime: st.ModTime().UnixNano()}
	if err := db.Save(record, task.Block{Length: st.Size(), Hash: blake3.Sum256(data)}); err != nil {
		t.Fatal(err)
	}
	m, err := core.New(db, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := &TaskService{manager: m}
	p, err := s.ReadTaskPreview(record.ID, false)
	if err != nil || p.Kind != "text" || p.Text != string(data) {
		t.Fatalf("expected plain text, got %+v %v", p, err)
	}
	encoded, err := json.Marshal(p)
	if err != nil || strings.Contains(string(encoded), "example.invalid") || strings.Contains(string(encoded), record.Name) || strings.Contains(string(encoded), "<img") {
		t.Fatalf("unexpected IPC fields: %s", encoded)
	}
	if err := m.Trash(record.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{record.ID, record.Name, record.Path(), "../reader.db"} {
		if p, err := s.ReadTaskPreview(id, false); err == nil || p.Kind != "" || strings.Contains(err.Error(), dir) {
			t.Fatal("read an unauthorized file or leaked a path")
		}
	}
}
