package foldersync

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func put(t *testing.T, root, name, data string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func want(t *testing.T, root, name, data string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(b) != data {
		t.Fatalf("%s = %q, %v", name, b, err)
	}
}

func TestFolderSyncPreviewAndCopy(t *testing.T) {
	r := Rule{Source: t.TempDir(), Target: t.TempDir(), Recursive: true}
	put(t, r.Source, "sub/empty", "")
	put(t, r.Source, "sub/movie", "abc")
	put(t, r.Source, "same", "ok")
	put(t, r.Source, "different", "abc")
	put(t, r.Source, "blocked/file", "123")
	put(t, r.Target, "same", "ok")
	put(t, r.Target, "different", "xyz")
	put(t, r.Target, "blocked", "original")
	put(t, r.Target, "extra", "keep")
	p, err := Sync(t.Context(), r, true)
	if err != nil || p.Files != 2 || p.Folders != 1 || p.Bytes != 3 || p.Conflicts != 2 || p.Same != 1 {
		t.Fatal(p, err)
	}
	if _, err := os.Stat(filepath.Join(r.Target, "sub")); !os.IsNotExist(err) {
		t.Fatal("preview created subdir")
	}
	r.Recursive = false
	p, err = Sync(t.Context(), r, false)
	if err != nil || p.Skipped != 2 || p.Files != 0 {
		t.Fatal(p, err)
	}
	r.Recursive = true
	p, err = Sync(t.Context(), r, false)
	if err != nil || p.Files != 2 || p.Bytes != 3 || p.Conflicts != 2 {
		t.Fatal(p, err)
	}
	want(t, r.Target, "sub/movie", "abc")
	want(t, r.Target, "sub/empty", "")
	want(t, r.Target, "blocked", "original")
	want(t, r.Target, "extra", "keep")
	want(t, r.Target, "different", "xyz")
	want(t, r.Source, "different", "abc")
	p, err = Sync(t.Context(), r, false)
	if err != nil || p.Files != 0 || p.Same != 3 {
		t.Fatal(p, err)
	}
}

func TestFolderSyncEmptyDirectory(t *testing.T) {
	r := Rule{Source: t.TempDir(), Target: t.TempDir(), Recursive: true}
	if err := os.Mkdir(filepath.Join(r.Source, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		p, err := Sync(t.Context(), r, preview)
		if err != nil || p.Folders != 1 || p.Files != 0 || len(p.Changes) != 1 || p.Changes[0].Kind != "folder" {
			t.Fatal(p, err)
		}
		info, err := os.Stat(filepath.Join(r.Target, "empty"))
		if preview && !os.IsNotExist(err) || !preview && (err != nil || !info.IsDir()) {
			t.Fatal(preview, info, err)
		}
	}
}

func TestFolderSyncRootsAndCancellation(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put(t, a, "sub/item", "abc")
	child := filepath.Join(a, "sub")
	for _, r := range []Rule{{Source: a, Target: a}, {Source: child, Target: a}, {Source: a, Target: child}, {Source: ".", Target: b}, {Source: a, Target: filepath.Join(b, "missing")}} {
		if _, err := Sync(t.Context(), r, false); err == nil {
			t.Fatal(r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Sync(ctx, Rule{Source: a, Target: b, Recursive: true}, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if items, _ := os.ReadDir(b); len(items) != 0 {
		t.Fatal(items)
	}
}

func TestFolderSyncLinks(t *testing.T) {
	a, b, other := t.TempDir(), t.TempDir(), t.TempDir()
	put(t, other, "x/data", "private")
	put(t, a, "blocked/file", "local")
	if err := os.Symlink(other, filepath.Join(a, "link")); err != nil {
		t.Skip(err)
	}
	if err := os.Symlink(other, filepath.Join(b, "blocked")); err != nil {
		t.Fatal(err)
	}
	p, err := Sync(t.Context(), Rule{Source: a, Target: b, Recursive: true}, false)
	if err != nil || p.Skipped != 1 || p.Conflicts != 1 || p.Files != 0 {
		t.Fatal(p, err)
	}
	if _, err := os.Stat(filepath.Join(other, "file")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := Sync(t.Context(), Rule{Source: filepath.Join(a, "link", "x"), Target: b}, false); !errors.Is(err, ErrFolder) {
		t.Fatal(err)
	}
}

func TestFolderSyncSchedule(t *testing.T) {
	now := time.Now()
	s := Store{Dir: t.TempDir(), Now: func() time.Time { return now }}
	r := Rule{Source: t.TempDir(), Target: t.TempDir(), Recursive: true, Minutes: 15}
	put(t, r.Source, "private.txt", "first")
	if _, err := s.Preview(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.path()); !os.IsNotExist(err) {
		t.Fatal("preview persisted rule")
	}
	if err := s.Add(r); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(r); !errors.Is(err, ErrOverlap) {
		t.Fatal(err)
	}
	if err := s.Add(Rule{Source: r.Target, Target: r.Source}); !errors.Is(err, ErrOverlap) {
		t.Fatal(err)
	}
	if ran, err := s.Tick(t.Context()); err != nil || ran {
		t.Fatal(ran, err)
	}
	now = now.Add(15 * time.Minute)
	if ran, err := s.Tick(t.Context()); err != nil || !ran {
		t.Fatal(ran, err)
	}
	want(t, r.Target, "private.txt", "first")
	rules, err := s.List()
	if err != nil || len(rules) != 1 || rules[0].Result.Files != 1 || len(rules[0].Result.Changes) > 0 {
		t.Fatal(rules, err)
	}
	id := rules[0].ID
	if err := os.Rename(r.Source, r.Source+".offline"); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if ran, err := s.Tick(t.Context()); err != nil || !ran {
		t.Fatal(ran, err)
	}
	if rules, err = s.List(); err != nil || !rules[0].Failed || rules[0].Next <= now.UnixMilli() {
		t.Fatal(rules, err)
	}
	if err := os.Rename(r.Source+".offline", r.Source); err != nil {
		t.Fatal(err)
	}
	put(t, r.Source, "new.txt", "after recovery")
	now = now.Add(15 * time.Minute)
	if ran, err := s.Tick(t.Context()); err != nil || !ran {
		t.Fatal(ran, err)
	}
	want(t, r.Target, "new.txt", "after recovery")
	if rules, err = s.List(); err != nil || rules[0].Failed || rules[0].Result.Same != 1 {
		t.Fatal(rules, err)
	}
	if err := s.Change(id, 0, false); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if ran, err := s.Tick(t.Context()); err != nil || ran {
		t.Fatal(ran, err)
	}
	if err := s.Change(id, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Run(t.Context(), id); !errors.Is(err, ErrRule) {
		t.Fatal(err)
	}
	want(t, r.Target, "private.txt", "first")
	put(t, s.Dir, "folder-sync.json", "bad")
	if _, err := s.Tick(t.Context()); !errors.Is(err, ErrRules) {
		t.Fatal(err)
	}
}

func TestFolderSyncLateConflict(t *testing.T) {
	path := t.TempDir()
	put(t, path, "staged", "copied bytes")
	put(t, path, "existing", "user bytes")
	dir, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err := publish(dir, "staged", "existing"); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	want(t, path, "existing", "user bytes")
	want(t, path, "staged", "copied bytes")
	if err := publish(dir, "staged", "x"); err != nil {
		t.Fatal(err)
	}
	want(t, path, "x", "copied bytes")
}

func TestFolderSyncWindowsPaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows paths")
	}
	for _, p := range []string{`Z:\Backup`, `\\nas\share`, `\\nas\share\photos`, `C:\Users\Public`} {
		if !validPath(p) {
			t.Error(p)
		}
	}
	for _, p := range []string{`Z:folder`, `\\?\C:\Data`, `\\.\device`, `\\host`, `..\other`} {
		if validPath(p) {
			t.Error(p)
		}
	}
}
