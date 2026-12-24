package lan

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"downplus/internal/lan/batch"
)

func diffFile(id, name, content string) batch.Entry {
	return batch.Entry{ID: id, Path: name, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
}

func diffWrite(t *testing.T, dir, name, content string) string {
	t.Helper()
	target := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return target
}

func checkDiff(t *testing.T, s *Store, dir string, m batch.Manifest, unchanged, conflicts []string) Preview {
	t.Helper()
	p, err := s.preview(t.Context(), "peer", dir, "sync", m)
	if err != nil || p.Folder != filepath.Base(dir) || p.Names == nil || p.Unchanged == nil || p.Conflicts == nil ||
		!slices.Equal(p.Unchanged, unchanged) || !slices.Equal(p.Conflicts, conflicts) {
		t.Fatalf("unexpected preview %+v: %v", p, err)
	}
	return p
}

func TestSyncPreviewIncremental(t *testing.T) {
	s := testStore(t, t.TempDir())
	dir := t.TempDir()
	m := batch.Manifest{ID: "first", Entries: []batch.Entry{
		{ID: "root", Directory: true, Path: "tree"},
		{ID: "sub", Directory: true, Path: "tree/sub"},
		diffFile("a", "tree/sub/a", "old"), diffFile("b", "tree/b", "stable"),
	}}
	checkDiff(t, s, dir, m, nil, nil)
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("preview created files or staging", entries, err)
	}
	diffWrite(t, dir, "tree/sub/a", "old")
	diffWrite(t, dir, "tree/b", "stable")
	checkDiff(t, s, dir, m, []string{"root", "sub", "a", "b"}, nil)
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "root"}, {ID: "a"}, {ID: "b"}}); err != nil {
		t.Fatal(err)
	}
	m.ID = "second"
	m.Entries[2] = diffFile("changed", "tree/sub/a", "new")
	m.Entries = append(m.Entries, diffFile("new", "tree/c", "hello"))
	p := checkDiff(t, s, dir, m, []string{"root", "sub", "b"}, []string{"changed"})
	if len(p.Names) != 1 || p.Names["changed"] == "" {
		t.Fatal("expected a copy suggestion only for the changed file", p)
	}
	m.Entries = m.Entries[:2]
	checkDiff(t, s, dir, m, []string{"root", "sub"}, nil)
	for file, want := range map[string]string{"tree/sub/a": "old", "tree/b": "stable"} {
		if b, err := os.ReadFile(filepath.Join(dir, file)); err != nil || string(b) != want {
			t.Fatal("local content changed or deleted", file, err)
		}
	}
}

func TestSyncPreviewKeptCopy(t *testing.T) {
	profile, dir := t.TempDir(), t.TempDir()
	s := testStore(t, profile)
	m := batch.Manifest{ID: "first", Entries: []batch.Entry{
		{ID: "root", Directory: true, Path: "tree"},
		diffFile("a", "tree/a.txt", "sent"), diffFile("b", "tree/b.txt", "data"),
	}}
	diffWrite(t, dir, "tree/a.txt", "mine")
	diffWrite(t, dir, "tree/A (2).txt", "older")
	p := checkDiff(t, s, dir, m, []string{"root"}, []string{"a"})
	name := p.Names["a"]
	if name == "" || strings.EqualFold(name, "a (2).txt") || strings.ContainsAny(name, `/\`) {
		t.Fatal("unsafe copy suggestion", p)
	}
	copyPath := diffWrite(t, dir, "tree/"+name, "sent")
	// Even a matching sibling is not a baseline unless explicitly chosen.
	checkDiff(t, s, dir, m, []string{"root"}, []string{"a"})
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "a", Name: name}}); err != nil {
		t.Fatal(err)
	}
	diffWrite(t, dir, "tree/b.txt", "data")
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "b"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = testStore(t, profile)
	m.ID, m.Entries[1].ID = "again", "new_id"
	checkDiff(t, s, dir, m, []string{"root", "new_id", "b"}, nil)
	if p, err := s.preview(t.Context(), "other", dir, "sync", m); err != nil || !slices.Equal(p.Conflicts, []string{"new_id"}) {
		t.Fatal("copy baseline leaked across peers", p, err)
	}
	other := t.TempDir()
	diffWrite(t, other, "tree/a.txt", "mine")
	diffWrite(t, other, "tree/"+name, "sent")
	checkDiff(t, s, other, m, []string{"root"}, []string{"new_id"})
	st, err := os.Stat(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	diffWrite(t, dir, "tree/"+name, "edit")
	if err := os.Chtimes(copyPath, st.ModTime(), st.ModTime()); err != nil {
		t.Fatal(err)
	}
	p = checkDiff(t, s, dir, m, []string{"root", "b"}, []string{"new_id"})
	if p.Names["new_id"] == "" || p.Names["new_id"] == name {
		t.Fatal("edited copy not protected", p)
	}
}

func TestSyncPreviewBaselineBounded(t *testing.T) {
	s := testStore(t, t.TempDir())
	dir := t.TempDir()
	m := batch.Manifest{ID: "sync", Entries: []batch.Entry{
		{ID: "root", Directory: true, Path: "tree"}, diffFile("a", "tree/a", "sent"),
	}}
	checkDiff(t, s, dir, m, nil, nil)
	if _, err := s.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<4096)
		INSERT INTO sync_versions(scope,version,name) SELECT 'old',CAST(n AS TEXT),'copy' FROM seq`); err != nil {
		t.Fatal(err)
	}
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "a", Name: "copy"}}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT count(*) FROM sync_versions`).Scan(&count); err != nil || count != 4096 {
		t.Fatal("unbounded version storage", count, err)
	}
	var scope, version, name string
	if err := s.db.QueryRow(`SELECT scope,version,name FROM sync_versions ORDER BY rowid DESC LIMIT 1`).Scan(&scope, &version, &name); err != nil ||
		len(scope) != 64 || len(version) != 64 || strings.Contains(scope, dir) || strings.Contains(scope, "peer") || name != "copy" {
		t.Fatal("invalid version record", scope, version, name, err)
	}
}

func TestSyncPreviewFilesAndLibrary(t *testing.T) {
	s := testStore(t, t.TempDir())
	dir := t.TempDir()
	diffWrite(t, dir, "a.txt", "same")
	m := batch.Manifest{ID: "offer", Entries: []batch.Entry{diffFile("a", "a.txt", "same"), diffFile("b", "a (2).txt", "")}}
	for _, kind := range []string{"files", "library"} {
		p, err := s.preview(t.Context(), "peer", dir, kind, m)
		if err != nil || !slices.Equal(p.Conflicts, []string{"a"}) || p.Unchanged == nil || len(p.Unchanged) != 0 || p.Names["a"] == "" {
			t.Fatal(kind, p, err)
		}
		plan := batch.Manifest{ID: m.ID, Entries: slices.Clone(m.Entries)}
		plan.Entries[0].Path = p.Names["a"]
		if ids, err := batch.Conflicts(dir, plan); err != nil || len(ids) != 0 {
			t.Fatal("suggestion collides with another entry", ids, err)
		}
	}
}

func TestSyncPreviewRejectsInvalidRoots(t *testing.T) {
	s := testStore(t, t.TempDir())
	dir := t.TempDir()
	root := batch.Entry{ID: "root", Path: "tree", Directory: true}
	file := diffFile("file", "tree/a", "")
	m := batch.Manifest{ID: "sync", Entries: []batch.Entry{file, root}}
	if !validSync(m) {
		t.Fatal("directory need not be first")
	}
	for _, entries := range [][]batch.Entry{
		nil, {file}, {diffFile("file", "a", "")}, {root, {ID: "other", Path: "other", Directory: true}},
		{root, diffFile("file", "tree2/a", "")}, {root, diffFile("file", "tree/../outside", "")},
	} {
		bad := batch.Manifest{ID: m.ID, Entries: entries}
		if _, err := s.preview(t.Context(), "peer", dir, "sync", bad); err == nil || validSync(bad) {
			t.Fatal("accepted invalid sync manifest", entries)
		}
	}
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "file", Name: "../outside"}}); err == nil {
		t.Fatal("accepted non-basename target")
	}
	offline := filepath.Join(dir, "offline")
	if _, err := s.preview(t.Context(), "peer", offline, "sync", m); err == nil {
		t.Fatal("offline parent considered empty")
	}
	if _, err := os.Lstat(offline); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("offline parent created", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.preview(ctx, "peer", dir, "sync", m); !errors.Is(err, context.Canceled) {
		t.Fatal("preview ignored cancellation", err)
	}
}

func TestSyncPreviewRejectsLinks(t *testing.T) {
	s := testStore(t, t.TempDir())
	dir, outside := t.TempDir(), t.TempDir()
	m := batch.Manifest{ID: "sync", Entries: []batch.Entry{
		{ID: "root", Directory: true, Path: "tree"}, diffFile("a", "tree/a", "sent"),
	}}
	target := diffWrite(t, outside, "a", "sent")
	if err := os.Symlink(outside, filepath.Join(dir, "tree")); err != nil {
		t.Skip("symlinks unavailable", err)
	}
	if _, err := s.preview(t.Context(), "peer", dir, "sync", m); err == nil {
		t.Fatal("followed linked directory")
	}
	dir = t.TempDir()
	diffWrite(t, dir, "tree/a", "mine")
	if err := os.Symlink(target, filepath.Join(dir, "tree", "copy")); err != nil {
		t.Fatal(err)
	}
	if err := s.baseline("peer", dir, m, []batch.Choice{{ID: "a", Name: "copy"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.preview(t.Context(), "peer", dir, "sync", m); err == nil {
		t.Fatal("followed linked copy")
	}
}
