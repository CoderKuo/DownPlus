package batch

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func reject(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("unexpected success")
	}
}
func put(t *testing.T, name string, data []byte) {
	t.Helper()
	must(t, os.MkdirAll(filepath.Dir(name), 0700))
	must(t, os.WriteFile(name, data, 0600))
}
func checkData(t *testing.T, name string, want []byte) {
	t.Helper()
	b, err := os.ReadFile(name)
	must(t, err)
	if !bytes.Equal(b, want) {
		t.Fatalf("%s content mismatch", name)
	}
}
func choices(m Manifest) []Choice {
	var c []Choice
	for _, e := range m.Entries {
		c = append(c, Choice{ID: e.ID})
	}
	return c
}
func one(name string, data []byte) Manifest {
	return Manifest{"batch", []Entry{{ID: "file", Path: name, Size: int64(len(data)), SHA256: sum(data)}}}
}
func receive(t *testing.T, dir string, m Manifest, c []Choice, resume bool) *Receiver {
	t.Helper()
	r, err := Open(dir, m, c, resume)
	must(t, err)
	t.Cleanup(r.Close)
	return r
}
func send(t *testing.T, s *Source, r *Receiver) {
	t.Helper()
	for {
		c, ok := r.Next()
		if !ok {
			break
		}
		b, err := s.Read(t.Context(), c)
		must(t, err)
		must(t, r.Write(t.Context(), c, b, sum(b)))
	}
}

func TestTreeRestartAndSubset(t *testing.T) {
	ctx := t.Context()
	src := filepath.Join(t.TempDir(), "tree")
	dst := t.TempDir()
	big := bytes.Repeat([]byte("abc"), BlockSize+10)
	put(t, filepath.Join(src, "a", "big"), big)
	put(t, filepath.Join(src, "small"), []byte("abc"))
	put(t, filepath.Join(src, "zero"), nil)
	must(t, os.Mkdir(filepath.Join(src, "empty"), 0700))
	paths := []string{src}
	s, err := Select(ctx, paths)
	must(t, err)
	defer s.Close()
	m := s.Manifest()
	if len(m.Entries) != 6 || m.Entries[0].Path != "tree" || !m.Entries[0].Directory || m.Total() != int64(len(big)+3) {
		t.Fatal(m)
	}
	large := m.Entries[2]
	if large.Path != "tree/a/big" {
		t.Fatal(large)
	}
	c := choices(m)
	c[4].Name = "renamed"
	r := receive(t, dst, m, c, false)
	cur, ok := r.Next()
	if !ok || cur.ID != large.ID || cur.Offset != 0 {
		t.Fatal(cur)
	}
	b, err := s.Read(ctx, cur)
	must(t, err)
	must(t, r.Write(ctx, cur, b, sum(b)))
	if done, total := r.Progress(); done != BlockSize || total != m.Total() {
		t.Fatal(done, total)
	}
	reject(t, r.Finish(ctx))
	_, err = Open(dst, m, c, true)
	reject(t, err)
	reject(t, Discard(dst, m, c))
	r.Close()
	s.Close()
	if _, err := os.Stat(filepath.Join(dst, "tree")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	_, err = Open(dst, m, c, false)
	reject(t, err)
	_, err = Open(dst, m, choices(m), true)
	reject(t, err)
	reject(t, Discard(dst, m, choices(m)))
	s, err = Restore(ctx, paths, m)
	must(t, err)
	defer s.Close()
	if !reflect.DeepEqual(s.Manifest(), m) {
		t.Fatal("changed restored manifest")
	}
	r = receive(t, dst, m, c, true)
	if cur, ok := r.Next(); !ok || cur.Offset != BlockSize {
		t.Fatal(cur)
	}
	send(t, s, r)
	must(t, r.Finish(ctx))
	checkData(t, filepath.Join(dst, "tree", "a", "big"), big)
	checkData(t, filepath.Join(dst, "tree", "renamed"), []byte("abc"))
	checkData(t, filepath.Join(dst, "tree", "zero"), nil)
	e, err := Inspect(ctx, dst, "tree/empty")
	must(t, err)
	if !e.Directory {
		t.Fatal(e)
	}
	e, err = Inspect(ctx, dst, large.Path)
	must(t, err)
	if e.SHA256 != large.SHA256 || e.Size != large.Size {
		t.Fatal(e)
	}
	_, err = Inspect(ctx, dst, "tree/missing")
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	sub, err := s.Subset([]string{large.ID})
	must(t, err)
	defer sub.Close()
	s.Close()
	sm := sub.Manifest()
	must(t, sm.Validate())
	if len(sm.Entries) != 1 || sm.Entries[0] != large {
		t.Fatal(sm)
	}
	dst = t.TempDir()
	r = receive(t, dst, sm, choices(sm), false)
	send(t, sub, r)
	must(t, r.Finish(ctx))
	checkData(t, filepath.Join(dst, "tree", "a", "big"), big)
}

func TestInvalidAndCollisions(t *testing.T) {
	for _, name := range []string{"", "..", ".", "/file", "a//b", "../file", "a/../../b", `a\b`, "c:/f", "aux", "nul.txt", "LPT³.log", "COM1 .log", ".downplus/state", "file.", "file ", "a:b", "a\x00b", "a\u202eb", "Desktop.ini", "abc／def", strings.Repeat("a/", 32) + "b", strings.Repeat(strings.Repeat("a", 200)+"/", 3) + "b"} {
		t.Run(name, func(t *testing.T) {
			reject(t, one(name, nil).Validate())
			_, err := Inspect(t.Context(), t.TempDir(), name)
			reject(t, err)
		})
	}
	for _, pair := range [][2]string{{"a", "a"}, {"A/a", "a/b"}, {"É", "e\u0301"}, {"Straße", "strasse"}, {"f/x", "f"}, {"f", "f/x"}} {
		m := one(pair[0], nil)
		m.Entries = append(m.Entries, Entry{ID: "second", Path: pair[1], SHA256: sum(nil)})
		reject(t, m.Validate())
	}
	m := one("sub/f", nil)
	m.Entries = append(m.Entries, Entry{ID: "sub", Path: "sub", Directory: true})
	must(t, m.Validate())
	for _, c := range [][]Choice{nil, {{"sub", "a"}}, {{"file", "../a"}}, {{"file", "a/b"}}, {{"unknown", ""}}, {{"file", ""}, {"file", ""}}} {
		_, err := Open(t.TempDir(), m, c, false)
		reject(t, err)
	}
	m.Entries[0].Size = maxTotal
	must(t, m.Validate())
	m.Entries[0].Size++
	reject(t, m.Validate())
	m.Entries = make([]Entry, maxEntries+1)
	reject(t, m.Validate())
}

func TestSyncRestoresOnlyOriginalFiles(t *testing.T) {
	ctx := t.Context()
	dir := filepath.Join(t.TempDir(), "tree")
	name := filepath.Join(dir, "nested", "mine.txt")
	put(t, name, []byte("mine"))
	src, err := SyncSource(ctx, dir, nil)
	must(t, err)
	defer src.Close()
	m := src.Manifest()
	put(t, filepath.Join(dir, "nested", "new.txt"), []byte("from other side"))
	must(t, src.Check())
	restored, err := SyncSource(ctx, dir, &m)
	must(t, err)
	defer restored.Close()
	if !reflect.DeepEqual(restored.Manifest(), m) || len(m.Entries) != 3 {
		t.Fatal("the approved selection grew on restart")
	}
	put(t, name, []byte("edit"))
	_, err = SyncSource(ctx, dir, &m)
	reject(t, err)
	must(t, os.Rename(dir, dir+"-offline"))
	reject(t, restored.Check())
	_, err = SyncSource(ctx, dir, &m)
	reject(t, err)
	put(t, name, []byte("mine"))
	reject(t, src.Check())
}

func TestSourceChangeAndReadBounds(t *testing.T) {
	ctx := t.Context()
	src := filepath.Join(t.TempDir(), "file")
	put(t, src, []byte("old"))
	info, err := os.Stat(src)
	must(t, err)
	s, err := Select(ctx, []string{src})
	must(t, err)
	defer s.Close()
	m := s.Manifest()
	id := m.Entries[0].ID
	for _, c := range []Cursor{{id, -1}, {id, 1}, {id, BlockSize}, {"unknown", 0}} {
		_, err = s.Read(ctx, c)
		reject(t, err)
	}
	put(t, src, []byte("new"))
	must(t, os.Chtimes(src, info.ModTime(), info.ModTime()))
	_, err = s.Read(ctx, Cursor{ID: id})
	reject(t, err)
	_, err = Restore(ctx, []string{src}, m)
	reject(t, err)
	must(t, os.Remove(src))
	reject(t, s.Check())
}

func TestValidationCancelAndIO(t *testing.T) {
	ctx := t.Context()
	data := []byte("abc")
	m := one("target", data)
	dst := t.TempDir()
	c := choices(m)
	r := receive(t, dst, m, c, false)
	cur, _ := r.Next()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	reject(t, r.Write(canceled, cur, data, sum(data)))
	reject(t, r.Write(ctx, Cursor{cur.ID, 1}, data, sum(data)))
	reject(t, r.Write(ctx, cur, data, "bad"))
	reject(t, r.Write(ctx, cur, data[:1], sum(data[:1])))
	wrong := []byte("bad")
	must(t, r.Write(ctx, cur, wrong, sum(wrong)))
	reject(t, r.Finish(ctx))
	r.Cancel()
	if _, err := os.Stat(filepath.Join(dst, "target")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	r = receive(t, dst, m, c, false)
	must(t, r.stage.file.Close())
	reject(t, r.Write(ctx, cur, data, sum(data)))
	if done, _ := r.Progress(); done != 0 {
		t.Fatal(done)
	}
	r.Close()
	must(t, Discard(dst, m, c))
	must(t, Discard(dst, m, c))
	r = receive(t, dst, m, c, false)
	must(t, r.stage.dir.Remove(r.stage.part(0)))
	reject(t, r.Write(ctx, cur, data, sum(data)))
	r.Cancel()
	entries, err := os.ReadDir(filepath.Join(dst, stageName))
	must(t, err)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
}

func TestDiskFullRetriesOnlyUncommittedBlock(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	body := bytes.Repeat([]byte("a"), BlockSize+256)
	m := one("completed.bin", body)
	r := receive(t, dir, m, choices(m), false)
	first, _ := r.Next()
	must(t, r.Write(ctx, first, body[:BlockSize], sum(body[:BlockSize])))
	next, _ := r.Next()
	last := body[BlockSize:]
	err := r.write(ctx, next, last, sum(last), func(f *os.File, b []byte, at int64) (int, error) {
		n, err := f.WriteAt(b[:len(b)/2], at)
		must(t, err)
		return n, syscall.ENOSPC
	})
	if !errors.Is(err, syscall.ENOSPC) {
		t.Fatal(err)
	}
	if done, _ := r.Progress(); done != BlockSize {
		t.Fatal("short write advanced checkpoint", done)
	}
	reject(t, r.Finish(ctx))
	r.Close()
	if _, err := os.Stat(filepath.Join(dir, "completed.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published a partial file", err)
	}
	r = receive(t, dir, m, choices(m), true)
	if cur, ok := r.Next(); !ok || cur != next {
		t.Fatal("lost the last good checkpoint", cur)
	}
	must(t, r.Write(ctx, next, last, sum(last)))
	must(t, r.Finish(ctx))
	checkData(t, filepath.Join(dir, "completed.bin"), body)
}

func TestCancelledSelectionAndResume(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "source")
	body := []byte("committed")
	put(t, path, body)
	src, err := Select(ctx, []string{path})
	must(t, err)
	defer src.Close()
	m := src.Manifest()
	c := choices(m)
	r := receive(t, dir, m, c, false)
	send(t, src, r)
	r.Close()
	cancel()
	if err := src.CheckContext(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := ConflictsContext(ctx, dir, m); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := OpenContext(ctx, dir, m, c, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	r = receive(t, dir, m, c, true)
	must(t, r.Finish(t.Context()))
	checkData(t, filepath.Join(dir, "source"), body)
}
func TestConcurrentPublicationAndConflicts(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	put(t, filepath.Join(dir, "É"), nil)
	m := one("e\u0301", nil)
	ids, err := Conflicts(dir, m)
	must(t, err)
	if !reflect.DeepEqual(ids, []string{"file"}) {
		t.Fatal(ids)
	}
	if _, err := os.Stat(filepath.Join(dir, stageName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	data := []byte("complete")
	m = one("winner", data)
	receivers := make([]*Receiver, 2)
	for i := range receivers {
		m.ID += "x"
		r := receive(t, dir, m, choices(m), false)
		receivers[i] = r
		cur, _ := r.Next()
		must(t, r.Write(ctx, cur, data, sum(data)))
	}
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for _, r := range receivers {
		wg.Go(func() { results <- r.Finish(ctx); r.Cancel() })
	}
	wg.Wait()
	a, b := <-results, <-results
	if (a == nil) == (b == nil) {
		t.Fatal(a, b)
	}
	checkData(t, filepath.Join(dir, "winner"), data)
	m = one("other", data)
	r := receive(t, dir, m, choices(m), false)
	cur, _ := r.Next()
	must(t, r.Write(ctx, cur, data, sum(data)))
	put(t, filepath.Join(dir, "other"), []byte("user"))
	reject(t, r.Finish(ctx))
	r.Cancel()
	checkData(t, filepath.Join(dir, "other"), []byte("user"))
}

func TestTornCheckpointAndBinding(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	b := bytes.Repeat([]byte("a"), BlockSize+1)
	m := one("f", b)
	c := choices(m)
	r := receive(t, dir, m, c, false)
	cur, _ := r.Next()
	must(t, r.Write(ctx, cur, b[:BlockSize], sum(b[:BlockSize])))
	cur, _ = r.Next()
	must(t, r.Write(ctx, cur, b[BlockSize:], sum(b[BlockSize:])))
	offset := r.stage.headerSize() + int64(r.stage.slot)*recordSize
	_, err := r.stage.file.WriteAt(make([]byte, recordSize), offset)
	must(t, err)
	r.Close()
	changed := one("f", []byte("not the original offer"))
	_, err = Open(dir, changed, c, true)
	reject(t, err)
	reject(t, Discard(dir, changed, c))
	r = receive(t, dir, m, c, true)
	if next, ok := r.Next(); !ok || next != cur {
		t.Fatal(next, ok)
	}
	must(t, r.Write(ctx, cur, b[BlockSize:], sum(b[BlockSize:])))
	must(t, r.Finish(ctx))
	checkData(t, filepath.Join(dir, "f"), b)
}

func TestResumeChecksCommittedBlocks(t *testing.T) {
	ctx := t.Context()
	first := []byte("short")
	body := bytes.Repeat([]byte{7}, BlockSize+3)
	m := one("first", first)
	m.Entries = append(m.Entries,
		Entry{ID: "dir", Path: "dir", Directory: true},
		Entry{ID: "empty", Path: "dir/empty", SHA256: sum(nil)},
		Entry{ID: "last", Path: "dir/last", Size: int64(len(body)), SHA256: sum(body)})
	c := choices(m)
	for _, mode := range []string{"retry", "first-file", "second-file", "digest", "truncated", "complete"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			r := receive(t, dir, m, c, false)
			for _, data := range [][]byte{first, body[:BlockSize]} {
				cur, _ := r.Next()
				must(t, r.Write(ctx, cur, data, sum(data)))
			}
			next, _ := r.Next()
			last := body[BlockSize:]
			if mode == "complete" {
				must(t, r.Write(ctx, next, last, sum(last)))
			}
			state := filepath.Join(dir, stageName, r.stage.name)
			part := filepath.Join(dir, stageName, r.stage.part(3))
			hash := r.stage.hashOffset(1)
			r.Close()
			switch mode {
			case "first-file":
				put(t, filepath.Join(dir, stageName, r.stage.part(0)), []byte("other"))
			case "second-file":
				put(t, part, bytes.Repeat([]byte{8}, BlockSize))
			case "digest", "complete":
				b, err := os.ReadFile(state)
				must(t, err)
				b[hash] ^= 1
				put(t, state, b)
			case "truncated":
				must(t, os.Truncate(state, hash+1))
			}
			r = receive(t, dir, m, c, true)
			if mode == "retry" {
				stopped, cancel := context.WithCancel(ctx)
				cancel()
				if !errors.Is(r.VerifyPrefix(stopped), context.Canceled) {
					t.Fatal("cancelled verification succeeded")
				}
				must(t, r.VerifyPrefix(ctx))
				must(t, r.Write(ctx, next, last, sum(last)))
				r.Close()
				r = receive(t, dir, m, c, true)
				must(t, r.Finish(ctx))
				checkData(t, filepath.Join(dir, "dir", "last"), body)
				return
			}
			if mode == "complete" {
				// The whole-file hash alone would pass: only the saved digest changed.
				reject(t, r.Finish(ctx))
			} else {
				reject(t, r.Write(ctx, next, last, sum(last)))
				st, err := os.Stat(part)
				must(t, err)
				if st.Size() != BlockSize {
					t.Fatal("appended before validating the prefix")
				}
			}
			reject(t, r.VerifyPrefix(ctx))
			if _, err := os.Stat(filepath.Join(dir, "first")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published an unverified file", err)
			}
			r.Close()
			must(t, Discard(dir, m, c))
		})
	}
}
func TestForeignStagingFiles(t *testing.T) {
	dir := t.TempDir()
	ctx := t.Context()
	data := []byte("new data")
	m := one("f", data)
	c := choices(m)
	r := receive(t, dir, m, c, false)
	foreign := filepath.Join(dir, "existing")
	put(t, foreign, []byte("mine"))
	part := filepath.Join(dir, stageName, r.stage.part(0))
	must(t, os.Remove(part))
	must(t, os.Link(foreign, part))
	cur, _ := r.Next()
	reject(t, r.Write(ctx, cur, data, sum(data)))
	r.Close()
	_, err := Open(dir, m, c, true)
	reject(t, err)
	reject(t, Discard(dir, m, c))
	checkData(t, part, []byte("mine"))
	checkData(t, foreign, []byte("mine"))
}

func TestSymlink(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip(err)
	}
	put(t, filepath.Join(outside, "x"), []byte("old"))
	_, err := Inspect(t.Context(), dir, "link/x")
	reject(t, err)
	_, err = Select(t.Context(), []string{link})
	reject(t, err)
	_, err = Select(t.Context(), []string{filepath.Join(link, "x")})
	reject(t, err)
	m := one("link/y", nil)
	_, err = Open(dir, m, choices(m), false)
	reject(t, err)
	must(t, os.Symlink(outside, filepath.Join(dir, stageName)))
	m = one("f", nil)
	_, err = Open(dir, m, choices(m), false)
	reject(t, err)
}
