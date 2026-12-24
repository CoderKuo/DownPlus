package storage

import (
	"path/filepath"
	"testing"

	"downplus/internal/task"
)

func TestPortableRebasePreservesBlocksAndExternalPaths(t *testing.T) {
	base := t.TempDir()
	old := filepath.Join(base, "from", "Data")
	next := filepath.Join(base, "to", "Data")
	external := old + "-outside"
	db, err := Open(filepath.Join(base, "profile.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.RebasePortable(old))
	must(db.SetDirectory(filepath.Join(old, "sub")))
	b := task.Block{Length: 13}
	b.Hash[0] = 75
	for _, dir := range []string{old, external} {
		x, err := task.New(task.Input{URL: "https://example.test/file", Directory: dir})
		must(err)
		x.Checkpoint.PartialPath = filepath.Join(dir, "part.bin")
		must(db.Save(x, b))
	}
	must(db.RebasePortable(next))
	must(db.RebasePortable(next))
	_, directory, err := db.SchedulerSettings()
	must(err)
	if directory != filepath.Join(next, "sub") {
		t.Fatal(directory)
	}
	rows, err := db.Load()
	must(err)
	want := map[string]bool{next: true, external: true}
	for _, row := range rows {
		if !want[row.Directory] || row.Partial() != filepath.Join(row.Directory, "part.bin") {
			t.Fatal(row)
		}
		delete(want, row.Directory)
		blocks, err := db.Blocks(row.ID)
		must(err)
		if len(blocks) != 1 || blocks[0] != b {
			t.Fatal(blocks)
		}
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
	if err := db.RebasePortable(filepath.Join(base, "Other")); err == nil {
		t.Fatal("accepted unrelated profile")
	}
}
