package core

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/task"
)

func TestPortingWatchAtomicDedup(t *testing.T) {
	dir := t.TempDir()
	m := openManagerWithEngine(t, dir, nil, nil)
	hash := strings.Repeat("1", 64)
	inputs := []task.Input{{URL: "http://127.0.0.1/a"}, {URL: "http://127.0.0.1:80/a#alias"}, {URL: "http://127.0.0.1/b"}}
	db, err := sql.Open("sqlite", filepath.Join(dir, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`CREATE TRIGGER reject_pending BEFORE INSERT ON tasks WHEN (SELECT COUNT(*) FROM tasks) = 1 BEGIN SELECT RAISE(ABORT,'failed'); END;`); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CommitWatched(hash, inputs); err != databaseError {
		t.Fatal(err)
	}
	if handled, err := m.Watched(hash); err != nil || handled || len(m.List().Tasks) > 0 {
		t.Fatal(handled, err)
	}
	if _, err = db.Exec(`DROP TRIGGER reject_pending`); err != nil {
		t.Fatal(err)
	}
	if n, err := m.CommitWatched(hash, inputs); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	for _, x := range m.List().Tasks {
		if x.Status != task.Paused || !x.StartPaused {
			t.Fatal(x)
		}
		if err := m.Remove(x.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err = m.Close(); err != nil {
		t.Fatal(err)
	}
	m = openManagerWithEngine(t, dir, nil, nil)
	if handled, err := m.Watched(hash); err != nil || !handled {
		t.Fatal(handled, err)
	}
	if n, err := m.CommitWatched(hash, inputs); n != 0 || err != nil || len(m.List().Tasks) > 0 {
		t.Fatal(n, err)
	}
	hash = strings.Repeat("2", 64)
	if n, err := m.CommitWatched(hash, nil); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	if handled, err := m.Watched(hash); err != nil || !handled {
		t.Fatal(handled, err)
	}
}
