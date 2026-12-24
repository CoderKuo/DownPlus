package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/core"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func TestNamingDesktopReadOnlyCategorizedPreview(t *testing.T) {
	sh := isolatedShell(t)
	v := sh.current()
	v.AutoCategory = true
	sh.config.Store(&v)
	db, err := storage.Open(filepath.Join(v.Directory, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.New(db, nil, v.Directory, nil)
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	defer m.Close()
	s := &TaskService{manager: m, shell: sh}
	in := task.Input{URL: "https://example.test/a.pdf", StartPaused: true}
	dir := filepath.Join(v.Directory, category("a.pdf"))
	if hits, err := s.CheckDuplicates([]task.Input{in}); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview created category directory", err)
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.pdf"), []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	hits, err := s.CheckDuplicates([]task.Input{in})
	if err != nil || len(hits) != 1 || hits[0].Directory != dir || !hits[0].Local || hits[0].Suggested != "a (1).pdf" || len(m.List().Tasks) != 0 {
		t.Fatal(hits, err)
	}
	in.Name = hits[0].Suggested
	if err := s.LocateDuplicate(in); err == nil {
		t.Fatal("cannot locate a nonexistent file")
	}
	if err := s.Create(in); err != nil {
		t.Fatal(err)
	}
	item := m.List().Tasks[0]
	if item.Directory != dir || item.Name != in.Name {
		t.Fatal("preview path and creation path differ")
	}
	rule := core.RenameRule{Template: "{n}{ext}", Start: 8, Digits: 2}
	rows, err := s.PreviewRename([]string{item.ID}, rule)
	if err != nil || len(rows) != 1 || rows[0].After != "08.pdf" {
		t.Fatal(rows, err)
	}
	if result, err := s.RenameBatch(rule, rows); err != nil || len(result.Renamed) != 1 {
		t.Fatal(result, err)
	}
	v.Locale = "en-US"
	sh.config.Store(&v)
	rule.Pattern = "("
	if _, err := s.PreviewRename([]string{item.ID}, rule); err == nil || !strings.Contains(err.Error(), "regular expression") {
		t.Fatal("missing localized validation", err)
	}
}
