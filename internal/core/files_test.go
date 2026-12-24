package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/engine"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func TestRenameDeleteVerifiedFileAndProtectReplacement(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "content") }))
	defer srv.Close()
	m := openManager(t, dir)
	defer m.Close()
	must(t, m.Create(task.Input{URL: srv.URL + "/source"}))
	id := m.List().Tasks[0].ID
	x := stopped(t, m, id, task.Completed)
	taken := filepath.Join(dir, "existing")
	must(t, os.WriteFile(taken, []byte("keep"), 0600))
	if m.Rename(id, "existing") == nil || m.Rename(id, "../escape") == nil {
		t.Fatal("unsafe rename")
	}
	must(t, m.Rename(id, "renamed"))
	if _, err := os.Lstat(x.Path()); !os.IsNotExist(err) {
		t.Fatal("old name left behind", err)
	}
	newPath := filepath.Join(dir, "renamed")
	if data, err := os.ReadFile(newPath); err != nil || string(data) != "content" {
		t.Fatal("rename lost data", err)
	}
	must(t, m.Trash(id))
	must(t, m.RemoveWithFile(id))
	if _, err := os.Lstat(newPath); !os.IsNotExist(err) {
		t.Fatal("verified download not removed", err)
	}
	if _, err := m.Get(id); err != notFound {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(taken); err != nil || string(data) != "keep" {
		t.Fatal("overwrote an unrelated file", err)
	}
	must(t, m.Create(task.Input{URL: srv.URL + "/source"}))
	id = m.List().Tasks[0].ID
	x = stopped(t, m, id, task.Completed)
	st, err := os.Stat(x.Path())
	must(t, err)
	must(t, os.WriteFile(x.Path(), []byte("changed"), 0600))
	must(t, os.Chtimes(x.Path(), st.ModTime(), st.ModTime()))
	if m.RemoveWithFile(id) == nil || m.Rename(id, "not-ours") == nil {
		t.Fatal("accepted a replacement with same size and timestamp")
	}
	must(t, m.Remove(id))
	if got, err := os.ReadFile(x.Path()); err != nil || string(got) != "changed" {
		t.Fatal("removed replacement", err)
	}
}

func TestFileCareActionsRevalidateRevisionAndContent(t *testing.T) {
	dir := t.TempDir()
	const content = "verified duplicate content"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content) }))
	defer srv.Close()
	m := openManager(t, dir)
	defer m.Close()
	ids := make([]string, 2)
	for i, name := range []string{"one.pdf", "two.pdf"} {
		must(t, m.Create(task.Input{URL: srv.URL + "/source", Name: name}))
		for _, item := range m.List().Tasks {
			if item.Name == name {
				ids[i] = item.ID
			}
		}
		if ids[i] == "" {
			t.Fatalf("created task %q was not listed", name)
		}
	}
	items := make([]task.Task, 2)
	for i, id := range ids {
		items[i] = awaitTask(t, m, id, func(x task.Task) bool { return x.Status == task.Completed })
	}
	h := sha256.Sum256([]byte(content))
	digest := hex.EncodeToString(h[:])
	if err := m.RemoveFileCareDuplicate(ids[0], items[0].Revision-1, ids[1], items[1].Revision, digest); err == nil {
		t.Fatal("accepted stale removal revision")
	}
	if err := m.RemoveFileCareDuplicate(ids[0], items[0].Revision, ids[1], items[1].Revision, strings.Repeat("0", 64)); err == nil {
		t.Fatal("accepted wrong duplicate content hash")
	}
	if err := m.RenameFileCare(ids[1], items[1].Revision, strings.Repeat("0", 64), "文档 - two.pdf"); err == nil {
		t.Fatal("accepted wrong organizer hash")
	}
	if err := m.RenameFileCare(ids[1], items[1].Revision, digest, "not-a-category-suggestion.pdf"); err == nil {
		t.Fatal("accepted an unreviewed organizer name")
	}
	must(t, m.RenameFileCare(ids[1], items[1].Revision, digest, "文档 - two.pdf"))
	if _, err := os.Stat(filepath.Join(dir, "two.pdf")); !os.IsNotExist(err) {
		t.Fatal("organizer retained the previous path", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "文档 - two.pdf")); err != nil || string(data) != content {
		t.Fatal("organizer changed file contents", err)
	}
	updated, err := m.Get(ids[1])
	must(t, err)
	items[1] = updated
	must(t, m.RemoveFileCareDuplicate(ids[0], items[0].Revision, ids[1], items[1].Revision, digest))
	if _, err := m.Get(ids[0]); err != notFound {
		t.Fatal("duplicate task record remains", err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "one.pdf")); !os.IsNotExist(err) {
		t.Fatal("duplicate file remains", string(data), err)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "文档 - two.pdf")); err != nil || string(data) != content {
		t.Fatal("keeper file changed", err)
	}
}

func TestFileCarePreviewRevalidatesRevisionAndCheckpointContent(t *testing.T) {
	dir := t.TempDir()
	const content = "plain <script>not executed</script>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, content) }))
	defer srv.Close()
	m := openManager(t, dir)
	defer m.Close()
	must(t, m.Create(task.Input{URL: srv.URL + "/source", Name: "preview.txt"}))
	id := m.List().Tasks[0].ID
	item := awaitTask(t, m, id, func(x task.Task) bool { return x.Status == task.Completed })
	if _, err := m.PreviewFileCare(id, item.Revision-1); err == nil {
		t.Fatal("accepted stale preview revision")
	}
	preview, err := m.PreviewFileCare(id, item.Revision)
	if err != nil || preview["kind"] != "text" || preview["content"] != content {
		t.Fatalf("preview=%v err=%v", preview, err)
	}
	info, err := os.Stat(item.Path())
	must(t, err)
	changed := []byte(content)
	changed[0] = 'P'
	must(t, os.WriteFile(item.Path(), changed, 0600))
	must(t, os.Chtimes(item.Path(), info.ModTime(), info.ModTime()))
	if _, err := m.PreviewFileCare(id, item.Revision); err == nil {
		t.Fatal("preview trusted a same-size, same-time replacement")
	}
}

func TestPartialRenameAndSafeDelete(t *testing.T) {
	dir := t.TempDir()
	runs := make(heldEngine)
	m := openManagerWithEngine(t, dir, runs, nil)
	must(t, m.Create(task.Input{URL: "https://example.test/a"}))
	r := receive(t, runs)
	id, path := r.Task.ID, r.Task.Partial()
	data := []byte("half")
	must(t, os.WriteFile(path, data, 0600))
	st, err := os.Stat(path)
	must(t, err)
	cp := task.Checkpoint{ModTime: st.ModTime().UnixNano()}
	must(t, r.report(engine.Progress{Downloaded: 4, Total: 8, Checkpoint: &cp, Blocks: []task.Block{{Length: 4, Hash: blake3.Sum256(data)}}}))
	must(t, m.Pause(id))
	stopped(t, m, id, task.Paused)
	must(t, m.Rename(id, "later"))
	must(t, m.Resume(id))
	r = receive(t, runs)
	if r.Task.Partial() != path || r.Task.Name != "later" || r.Task.Downloaded != 4 {
		t.Fatal(r.Task)
	}
	must(t, m.Cancel(id))
	stopped(t, m, id, task.Cancelled)
	must(t, m.RemoveWithFile(id))
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("partial still present", err)
	}
	must(t, m.Create(task.Input{URL: "https://example.test/b", StartPaused: true}))
	x := m.List().Tasks[0]
	must(t, os.Mkdir(x.Partial(), 0700))
	if m.RemoveWithFile(x.ID) == nil {
		t.Fatal("accepted a directory")
	}
	if info, err := os.Stat(x.Partial()); err != nil || !info.IsDir() {
		t.Fatal("deleted a directory", err)
	}
}
