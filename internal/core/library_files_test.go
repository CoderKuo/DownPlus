package core

import (
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

// Seed real SQLite checkpoints without network or timing dependencies.
func completedLibraryFixture(t *testing.T, m *Manager, name, data string, expected bool) task.Task {
	t.Helper()
	item, err := task.New(task.Input{URL: "https://example.test/download", Directory: m.directory, Name: name})
	must(t, err)
	must(t, os.WriteFile(item.Path(), []byte(data), 0600))
	info, err := os.Stat(item.Path())
	must(t, err)
	item.Status, item.Revision, item.Downloaded, item.Total = task.Completed, 7, info.Size(), info.Size()
	item.Checkpoint = task.Checkpoint{Sealed: true, ModTime: info.ModTime().UnixNano(), Resource: task.Resource{Source: "source"}}
	if expected {
		item.ExpectedSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
		item.ExpectedSHA512 = fmt.Sprintf("%x", sha512.Sum512([]byte(data)))
	}
	var blocks []task.Block
	for offset := int64(0); offset < item.Total; offset += task.BlockSize {
		part := data[offset:min(item.Total, offset+task.BlockSize)]
		blocks = append(blocks, task.Block{Index: offset / task.BlockSize, Length: int64(len(part)), Hash: blake3.Sum256([]byte(part))})
	}
	must(t, m.store.Save(item, blocks...))
	m.mu.Lock()
	m.items[item.ID] = &entry{task: item}
	m.mu.Unlock()
	return item
}

func libraryRefs(items ...task.Task) []LibraryRef {
	refs := make([]LibraryRef, len(items))
	for i, item := range items {
		refs[i] = LibraryRef{item.ID, item.Revision}
	}
	return refs
}

func assertLibraryContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	must(t, err)
	if string(got) != want {
		t.Fatalf("unexpected content in %s", path)
	}
}

func TestLibraryBatchMovePersistsAndProtectsConflicts(t *testing.T) {
	dir, target, backup := t.TempDir(), t.TempDir(), t.TempDir()
	m := openManager(t, dir)
	a := completedLibraryFixture(t, m, "movie.bin", "video", true)
	b := completedLibraryFixture(t, m, "taken.bin", "original", false)
	c := completedLibraryFixture(t, m, "empty.txt", "", false)
	ctx := t.Context()
	must(t, m.CopyCompletedFile(ctx, a.ID, a.Revision, backup))
	assertLibraryContent(t, filepath.Join(backup, a.Name), "video")
	assertLibraryContent(t, a.Path(), "video")
	if err := m.CopyCompletedFile(ctx, a.ID, a.Revision, backup); err == nil {
		t.Fatal("overwrote a backup")
	}
	must(t, os.WriteFile(filepath.Join(target, b.Name), []byte("keep"), 0600))
	if _, err := m.MoveCompletedFiles(ctx, libraryRefs(a, a), target); err == nil {
		t.Fatal("accepted duplicate ids")
	}
	if _, err := m.MoveCompletedFiles(ctx, make([]LibraryRef, 101), target); err == nil {
		t.Fatal("accepted oversized batch")
	}
	rows, err := m.MoveCompletedFiles(ctx, libraryRefs(a, b, c), target)
	must(t, err)
	if len(rows) != 3 || rows[0].Code != "moved" || rows[1].Code != "occupied" || rows[2].Code != "moved" {
		t.Fatalf("%+v", rows)
	}
	assertLibraryContent(t, filepath.Join(target, b.Name), "keep")
	assertLibraryContent(t, b.Path(), "original")
	if _, err := os.Lstat(a.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("source not removed", err)
	}
	if err := m.MoveCompletedFile(ctx, a.ID, a.Revision, dir); !errors.Is(err, errLibraryChanged) {
		t.Fatal("stale version", err)
	}
	must(t, m.Close())
	m = openManager(t, dir)
	for _, old := range []task.Task{a, c} {
		item, err := m.Get(old.ID)
		must(t, err)
		if item.Directory != target || item.Name != old.Name || item.Revision != old.Revision+1 || item.Status != task.Completed {
			t.Fatalf("stale metadata: %+v", item)
		}
		st, err := os.Stat(item.Path())
		must(t, err)
		if !libraryMetadata(item, st) {
			t.Fatal("stale checkpoint")
		}
		must(t, m.Rename(item.ID, "new-"+item.Name))
	}
	assertLibraryContent(t, filepath.Join(target, "new-"+a.Name), "video")
}

func TestLibraryFailedSaveRollsBackOnlyNewDestination(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	m := openManager(t, dir)
	item := completedLibraryFixture(t, m, "record.bin", "content", false)
	db, err := sql.Open("sqlite", filepath.Join(dir, "downplus.db"))
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TRIGGER reject_move BEFORE UPDATE ON tasks BEGIN SELECT RAISE(FAIL, 'temporary failure'); END`)
	must(t, err)
	err = m.MoveCompletedFile(t.Context(), item.ID, item.Revision, target)
	if !errors.Is(err, databaseError) {
		t.Fatalf("expected SQLite failure, got %v", err)
	}
	assertLibraryContent(t, item.Path(), "content")
	entries, err := os.ReadDir(target)
	must(t, err)
	if len(entries) != 0 {
		t.Fatalf("rollback left files: %v", entries)
	}
	after, err := m.Get(item.ID)
	must(t, err)
	if after.Path() != item.Path() || after.Revision != item.Revision {
		t.Fatal("failed save changed in-memory state")
	}
}

func TestLibraryIntegrityUsesBothDigestsAndDurableBlocks(t *testing.T) {
	m := openManager(t, t.TempDir())
	valid := completedLibraryFixture(t, m, "two-blocks.bin", strings.Repeat("d", int(task.BlockSize)+3), true)
	plain := completedLibraryFixture(t, m, "plain.txt", "data", false)
	wrong := completedLibraryFixture(t, m, "bad-512.txt", "data", true)
	missing := completedLibraryFixture(t, m, "missing.txt", "missing", false)
	tampered := completedLibraryFixture(t, m, "changed.txt", "real", false)
	must(t, os.Remove(missing.Path()))
	info, err := os.Stat(tampered.Path())
	must(t, err)
	must(t, os.WriteFile(tampered.Path(), []byte("fake"), 0600))
	must(t, os.Chtimes(tampered.Path(), info.ModTime(), info.ModTime()))
	m.mu.Lock()
	m.items[wrong.ID].task.ExpectedSHA512 = strings.Repeat("0", 128)
	m.mu.Unlock()
	refs := libraryRefs(valid, plain, wrong, missing, tampered)
	results, err := m.VerifyCompletedFiles(t.Context(), refs)
	must(t, err)
	for i, want := range []string{"verified", "blocks", "mismatch", "missing", "mismatch"} {
		if results[i].Code != want {
			t.Fatalf("result %d: %+v", i, results[i])
		}
		after, err := m.Get(refs[i].ID)
		must(t, err)
		if after.Revision != refs[i].Revision {
			t.Fatal("read-only verification modified task")
		}
	}
	if results[0].SHA256 != valid.ExpectedSHA256 || results[0].SHA512 != valid.ExpectedSHA512 || results[4].SHA512 != fmt.Sprintf("%x", sha512.Sum512([]byte("fake"))) {
		t.Fatal("wrong calculated digests")
	}
	if err := m.MoveCompletedFile(t.Context(), tampered.ID, tampered.Revision, t.TempDir()); !errors.Is(err, errLibraryMismatch) {
		t.Fatalf("accepted same-size/mtime replacement: %v", err)
	}
	assertLibraryContent(t, tampered.Path(), "fake")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rows, err := m.MoveCompletedFiles(ctx, refs, t.TempDir())
	must(t, err)
	for _, row := range rows {
		if row.Code != "cancelled" {
			t.Fatalf("not cancelled: %+v", row)
		}
	}
}

func TestLibraryRecoveryUsesSizeThenHashesAndConfirmsAgain(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	m := openManager(t, dir)
	item := completedLibraryFixture(t, m, "old.txt", "known", false)
	sameSize := completedLibraryFixture(t, m, "other.txt", "other", true)
	must(t, os.Remove(item.Path()))
	must(t, os.Remove(sameSize.Path()))
	must(t, os.Mkdir(filepath.Join(root, "sub"), 0700))
	rel := filepath.Join("sub", "renamed.txt")
	for name, data := range map[string]string{item.Name: "wrong", "different-size": "x", "another.txt": "known", rel: "known", "temp.downplus": "known"} {
		must(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0600))
	}
	files := m.ListLibraryFiles()
	if len(files) != 2 || files[0].State != "missing" || files[1].State != "missing" {
		t.Fatalf("missing tasks not visible: %+v", files)
	}
	search, err := m.FindMissingFiles(t.Context(), libraryRefs(item, sameSize), root)
	must(t, err)
	if search.Checked != 3 || search.Limited || !slices.Equal(search.Items[0].Matches, []string{"another.txt", rel}) || search.Items[1].Code != "noMatch" {
		t.Fatalf("wrong matches: %+v", search)
	}
	pick := LibraryRecovery{item.ID, item.Revision, rel}
	recoverAs := func(p LibraryRecovery, want string) {
		t.Helper()
		rows, err := m.RecoverCompletedFiles(t.Context(), []LibraryRecovery{p}, root)
		must(t, err)
		if len(rows) != 1 || rows[0].Code != want {
			t.Fatalf("want %s, got %+v", want, rows)
		}
	}
	for _, bad := range []string{"../escape", filepath.Join(root, rel), "sub/../another.txt", "temp.downplus", ".", ""} {
		recoverAs(LibraryRecovery{item.ID, item.Revision, bad}, "unsafe")
	}
	recoverAs(LibraryRecovery{item.ID, item.Revision - 1, rel}, "changed")
	candidate := filepath.Join(root, rel)
	must(t, os.WriteFile(candidate, []byte("wrong"), 0600))
	recoverAs(pick, "mismatch")
	must(t, os.WriteFile(candidate, []byte("known"), 0600))
	must(t, os.WriteFile(item.Path(), []byte("unrelated"), 0600))
	recoverAs(pick, "changed")
	assertLibraryContent(t, item.Path(), "unrelated")
	must(t, os.Remove(item.Path()))
	recoverAs(pick, "recovered")
	recoverAs(pick, "changed")
	got, err := m.Get(item.ID)
	must(t, err)
	if got.Path() != candidate || got.Revision != item.Revision+1 || got.Status != task.Completed {
		t.Fatalf("recovery not committed: %+v", got)
	}
	assertLibraryContent(t, filepath.Join(root, "another.txt"), "known")
	assertLibraryContent(t, candidate, "known")
	must(t, m.Rename(item.ID, "again.txt"))
}

func TestLibraryBlocksReservedPathsAndBusyTasks(t *testing.T) {
	m := openManager(t, t.TempDir())
	item := completedLibraryFixture(t, m, "busy.bin", "content", true)
	other := completedLibraryFixture(t, m, "other.bin", "other", false)
	target := t.TempDir()
	must(t, m.Create(task.Input{URL: "https://example.test/new", Directory: target, Name: item.Name, StartPaused: true}))
	if err := m.MoveCompletedFile(t.Context(), item.ID, item.Revision, target); !errors.Is(err, nameTaken) {
		t.Fatalf("accepted reserved filename: %v", err)
	}
	if err := m.MoveCompletedFile(t.Context(), item.ID, item.Revision, "relative"); !errors.Is(err, errLibraryPath) {
		t.Fatal(err)
	}
	ref := libraryRefs(item)[0]
	must(t, m.withLibraryTask(t.Context(), ref, func(ctx context.Context, lease libraryLease) error {
		for _, err := range []error{m.Remove(item.ID), m.Trash(item.ID), m.Rename(item.ID, "no"), m.MoveCompletedFile(ctx, item.ID, ref.Revision, target)} {
			if !errors.Is(err, running) {
				t.Fatalf("lease not honored: %v", err)
			}
		}
		rows, err := m.VerifyCompletedFiles(ctx, libraryRefs(item, other))
		must(t, err)
		if rows[0].Code != "busy" || rows[1].Code != "blocks" {
			t.Fatalf("lease interfered with unrelated task: %+v", rows)
		}
		return nil
	}))
	must(t, m.Trash(item.ID))
	if err := m.MoveCompletedFile(t.Context(), item.ID, item.Revision, target); !errors.Is(err, inTrash) {
		t.Fatal(err)
	}
	if files := m.ListLibraryFiles(); len(files) != 1 || files[0].ID != other.ID {
		t.Fatal(files)
	}
}

func TestLibraryRejectsUnsealedAndUnprovenFiles(t *testing.T) {
	m := openManager(t, t.TempDir())
	item := completedLibraryFixture(t, m, "original.txt", "known", false)
	target := t.TempDir()
	for _, change := range []func(*task.Task){
		func(t *task.Task) { t.Checkpoint.Sealed = false },
		func(t *task.Task) { t.Checkpoint.Interrupted = true },
		func(t *task.Task) { t.Checkpoint.Conflict = true },
		func(t *task.Task) { t.Status = task.Downloading },
		func(t *task.Task) { t.BT = &task.TorrentInfo{} },
	} {
		broken := item
		change(&broken)
		if libraryEligible(broken) {
			t.Fatal("ineligible task accepted")
		}
	}
	// Corrupt or missing metadata cannot turn a size-only hit into ownership.
	db, err := sql.Open("sqlite", filepath.Join(m.directory, "downplus.db"))
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`DELETE FROM blocks WHERE task_id=?`, item.ID)
	must(t, err)
	rows, err := m.VerifyCompletedFiles(t.Context(), libraryRefs(item))
	must(t, err)
	if rows[0].Code != "unverified" || rows[0].SHA256 == "" || rows[0].SHA512 == "" {
		t.Fatal(rows)
	}
	if err := m.MoveCompletedFile(t.Context(), item.ID, item.Revision, target); !errors.Is(err, errLibraryNoProof) {
		t.Fatal(err)
	}
	must(t, os.Rename(item.Path(), filepath.Join(target, "same.txt")))
	result, err := m.FindMissingFiles(t.Context(), libraryRefs(item), target)
	must(t, err)
	if result.Items[0].Code != "unverified" || result.Checked != 0 {
		t.Fatal(result)
	}
	rows, err = m.RecoverCompletedFiles(t.Context(), []LibraryRecovery{{item.ID, item.Revision, "same.txt"}}, target)
	must(t, err)
	if rows[0].Code != "unverified" {
		t.Fatal(rows)
	}
	assertLibraryContent(t, filepath.Join(target, "same.txt"), "known")
}

func TestLibraryRejectsLinkedDirectoriesAndLeaves(t *testing.T) {
	dir, root, outside := t.TempDir(), t.TempDir(), t.TempDir()
	m := openManager(t, dir)
	item := completedLibraryFixture(t, m, "test.txt", "known", true)
	path := filepath.Join(outside, item.Name)
	must(t, os.WriteFile(path, []byte("known"), 0600))
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	must(t, os.Symlink(path, filepath.Join(root, "linked.txt")))
	if err := m.MoveCompletedFile(t.Context(), item.ID, item.Revision, link); !errors.Is(err, errLibraryPath) {
		t.Fatal(err)
	}
	must(t, os.Remove(item.Path()))
	report, err := m.FindMissingFiles(t.Context(), libraryRefs(item), root)
	must(t, err)
	if report.Checked != 0 || report.Items[0].Code != "noMatch" {
		t.Fatalf("followed a link: %+v", report)
	}
	for _, rel := range []string{"linked.txt", filepath.Join("link", item.Name)} {
		rows, err := m.RecoverCompletedFiles(t.Context(), []LibraryRecovery{{item.ID, item.Revision, rel}}, root)
		must(t, err)
		if rows[0].Code != "unsafe" {
			t.Fatal(rows)
		}
	}
	must(t, os.Symlink(path, item.Path()))
	rows, err := m.VerifyCompletedFiles(t.Context(), libraryRefs(item))
	must(t, err)
	if rows[0].Code != "unsafe" || rows[0].SHA256 != "" {
		t.Fatalf("hashed symlink: %+v", rows)
	}
	assertLibraryContent(t, path, "known")
}
