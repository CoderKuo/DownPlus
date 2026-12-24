package bt

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/engine"
	"downplus/internal/task"
)

func TestLocalTrackerAndSelectiveDownload(t *testing.T) {
	seedDir := t.TempDir()
	root := filepath.Join(seedDir, "collection")
	must(t, os.MkdirAll(filepath.Join(root, "b"), 0700))
	files := []struct {
		name string
		data []byte
	}{
		{"a.bin", bytes.Repeat([]byte("a"), 23000)},
		{"b/01.dat", bytes.Repeat([]byte("abc"), 18000)},
		{"b/02.dat", nil},
		{"c.bin", bytes.Repeat([]byte("c"), 80000)},
		{"d.bin", bytes.Repeat([]byte("d"), 40000)},
	}
	for _, f := range files {
		must(t, os.WriteFile(filepath.Join(root, f.name), f.data, 0600))
	}
	info := metainfo.Info{PieceLength: 16 << 10}
	must(t, info.BuildFromFilePath(root))
	mi := meta(t, info)
	seed, _ := localPeer(t, seedDir, mi, true)
	peer := []byte{127, 0, 0, 1, 0, 0}
	binary.BigEndian.PutUint16(peer[4:], uint16(seed.LocalPort()))
	payload, err := bencode.Marshal(map[string]any{"interval": 60, "peers": string(peer)})
	must(t, err)
	var announces atomic.Int32
	tracker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("info_hash") != mi.HashInfoBytes().AsString() || r.URL.Query().Get("keyid") != "private" {
			http.Error(w, "bad announce", 400)
			return
		}
		announces.Add(1)
		w.Write(payload)
	}))
	defer tracker.Close()
	mi.Announce = tracker.URL + "/announce?keyid=private"
	e := isolated(t.TempDir())
	e.newClient = func(cfg *torrent.ClientConfig) (*torrent.Client, error) {
		isolate(cfg)
		cfg.DisableTrackers = false // only the above httptest server
		return torrent.NewClient(cfg)
	}
	local, err := e.Import(fixture(t, t.TempDir(), mi))
	must(t, err)
	x, err := task.New(task.Input{URL: local, Directory: t.TempDir(), Name: "out", SelectedFiles: []int{1, 2, 4}, FilePriorities: map[int]int{0: 3, 1: 1, 4: 3}})
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	p, err := e.Prepare(ctx, x)
	must(t, err)
	must(t, e.Run(ctx, p, func(pr engine.Progress) error { persist(&x, pr); return nil }))
	if announces.Load() == 0 || x.Total != 94000 || x.Downloaded != x.Total || !x.Checkpoint.Sealed || !slices.Equal(x.BT.Trackers, []string{tracker.URL}) || x.BT.CompletedPieces >= x.BT.Pieces || has(x.Checkpoint.BTPieces, 0) {
		t.Fatal(announces.Load(), x, x.BT)
	}
	for i, priority := range []int{0, 1, 2, 0, 3} {
		f := files[i]
		reported := x.BT.Files[i]
		if reported.Priority != priority || reported.Path != f.name {
			t.Fatal(reported)
		}
		b, err := os.ReadFile(filepath.Join(x.Path(), f.name))
		if priority == 0 {
			if !errors.Is(err, os.ErrNotExist) || reported.Downloaded != 0 {
				t.Errorf("skipped file published %v %v", reported, err)
			}
		} else if err != nil || !bytes.Equal(b, f.data) || reported.Downloaded != int64(len(b)) {
			t.Errorf("broken selection %v %v", reported, err)
		}
	}
	// Even after a sealed checkpoint, changed user files must never be replaced.
	changed := filepath.Join(x.Path(), files[1].name)
	userData := bytes.Repeat([]byte("z"), len(files[1].data))
	must(t, os.WriteFile(changed, userData, 0600))
	p, err = e.Prepare(ctx, x)
	must(t, err)
	if err := e.Run(ctx, p, func(engine.Progress) error { return nil }); err != occupied {
		t.Fatal(err)
	}
	b, err := os.ReadFile(changed)
	must(t, err)
	if !bytes.Equal(b, userData) {
		t.Fatal("changed output overwritten")
	}
	must(t, os.WriteFile(changed, files[1].data, 0600))
	x.Status = task.Completed
	must(t, e.Cleanup(x))
}

func TestEmptyAndConflictingFiles(t *testing.T) {
	mi := meta(t, metainfo.Info{Name: "empty.bin", PieceLength: 16384})
	e := isolated(t.TempDir())
	local, err := e.Import(fixture(t, t.TempDir(), mi))
	must(t, err)
	x, err := task.New(task.Input{URL: local, Name: "safe", Directory: t.TempDir()})
	must(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	run := func(y task.Task) error {
		p, err := e.Prepare(ctx, y)
		if err != nil {
			return err
		}
		return e.Run(ctx, p, func(pr engine.Progress) error { persist(&x, pr); return nil })
	}
	for _, selected := range [][]int{{-1}, {1}} {
		y := x
		y.SelectedFiles = selected
		if err := run(y); err != badSelection {
			t.Fatal(err)
		}
	}
	y := x
	y.FilePriorities = map[int]int{0: 0}
	if err := run(y); err != badSelection {
		t.Fatal(err)
	}
	y = x
	y.Checkpoint.PartialPath = filepath.Join(t.TempDir(), "elsewhere")
	if err := run(y); err != badPath {
		t.Fatal(err)
	}
	must(t, os.Mkdir(x.Path(), 0700))
	if err := run(x); err != occupied {
		t.Fatal(err)
	}
	must(t, os.Remove(x.Path()))
	must(t, os.WriteFile(x.Partial(), []byte("user-owned"), 0600))
	if err := run(x); err != wrongHash {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(x.Partial()); string(data) != "user-owned" {
		t.Fatal("unrelated partial overwritten")
	}
	must(t, os.Remove(x.Partial()))
	y = x
	y.ExpectedSHA512 = strings.Repeat("0", 128)
	if err := run(y); err == nil {
		t.Fatal("bad digest accepted")
	}
	if _, err := os.Stat(x.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published before digest verification", err)
	}
	must(t, run(x))
	if st, err := os.Stat(filepath.Join(x.Path(), "empty.bin")); err != nil || st.Size() != 0 || x.Total != 0 || !x.Checkpoint.Sealed {
		t.Fatal(st, err, x)
	}
	x.Status = task.Completed
	dst := filepath.Join(x.Directory, "second-link")
	must(t, os.Link(x.Partial(), dst))
	if err := e.Cleanup(x); err == nil {
		t.Fatal("accepted multiply-linked partial")
	}
	must(t, os.Remove(dst))
	must(t, os.WriteFile(x.Partial(), bytes.Repeat([]byte("x"), 32), 0600))
	st, err := os.Stat(x.Partial())
	must(t, err)
	x.Checkpoint.ModTime = st.ModTime().UnixNano()
	if err := e.Cleanup(x); err == nil {
		t.Fatal("removed replacement")
	}
	if _, err := os.Stat(x.Partial()); err != nil {
		t.Fatal(err)
	}
}

func TestOutputSymlinkBlocked(t *testing.T) {
	base, other := t.TempDir(), t.TempDir()
	if err := os.Symlink(other, filepath.Join(base, "link")); err != nil {
		t.Skipf("no local symlink permission: %v", err)
	}
	root, err := os.OpenRoot(base)
	must(t, err)
	defer root.Close()
	if err := ensureDir(root, "link", true); err == nil {
		t.Fatal("followed symlink into external directory")
	}
	app := t.TempDir()
	must(t, os.Symlink(other, filepath.Join(app, "torrents")))
	e := isolated(app)
	mi := meta(t, metainfo.Info{Name: "safe", PieceLength: 1})
	if _, err = e.Import(fixture(t, t.TempDir(), mi)); err == nil {
		t.Fatal("followed cache symlink")
	}
	if files, err := os.ReadDir(other); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
}
