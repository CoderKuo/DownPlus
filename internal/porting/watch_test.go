package porting

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downplus/internal/engine/bt"
	"downplus/internal/task"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

func TestPortingWatchStableReviewRestart(t *testing.T) {
	app, folder := t.TempDir(), t.TempDir()
	seen := map[string]bool{}
	lookups := 0
	check := func(hash string) (bool, error) { lookups++; return seen[hash], nil }
	w := NewWatcher(app, check)
	now := time.Now()
	scan := func() WatchStatus {
		now = now.Add(watchInterval)
		w.scan(t.Context(), now)
		return w.Status()
	}
	path := filepath.Join(folder, "new.TXT")
	write := func(file, value string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "https://127.0.0.1/a")
	if scan().Enabled || scan().Waiting != 0 || lookups > 0 {
		t.Fatal("scanned by default")
	}
	if err := w.Configure(folder, true); err != nil {
		t.Fatal(err)
	}
	if s := scan(); s.Waiting != 1 || len(s.Pending) > 0 {
		t.Fatal(s)
	}
	const queryValue = "watch-query-marker-73ad"
	text := "\ufeff# a list\r\nhttps://127.0.0.1/a?sig=" + queryValue + "\r\nhttps://127.0.0.1/b\nhttps://127.0.0.1/b\n"
	write(path, text)
	write(filepath.Join(folder, "copy.txt"), text)
	write(filepath.Join(folder, "ignored.txt.part"), text)
	write(filepath.Join(folder, "broken.txt"), "https://127.0.0.1/ok\nnot a link")
	if err := os.Mkdir(filepath.Join(folder, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(folder, "child", "nested.txt"), "https://127.0.0.1/nested")
	if s := scan(); s.Waiting != 3 || len(s.Pending) != 0 {
		t.Fatal(s)
	}
	s := scan()
	if len(s.Pending) != 1 || s.Invalid != 1 || s.Pending[0].Count != 2 || s.Pending[0].Kind != "txt" {
		t.Fatal(s)
	}
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte(queryValue)) {
		t.Fatal("query in preview")
	}
	id := s.Pending[0].ID
	if _, err := w.Review("../new.TXT", true, nil, nil); err == nil {
		t.Fatal("accepted raw name")
	}
	commit := func(hash string, in []task.Input) (int, error) {
		if len(in) != 2 || !in[0].StartPaused || !in[1].StartPaused || seen[hash] {
			t.Fatal("unexpected commit")
		}
		seen[hash] = true
		return len(in), nil
	}
	if n, err := w.Review(id, true, nil, commit); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if _, err := w.Review(id, true, nil, commit); err == nil {
		t.Fatal("replayed review")
	}
	if len(scan().Pending) != 0 {
		t.Fatal("duplicate pending")
	}
	w = NewWatcher(app, check)
	scan()
	if s = scan(); !s.Enabled || len(s.Pending) != 0 {
		t.Fatal(s)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != text {
		t.Fatal("modified source", err)
	}
	write(path, "https://127.0.0.1/c")
	scan()
	s = scan()
	if len(s.Pending) != 1 {
		t.Fatal(s)
	}
	// Replace contents while preserving size and timestamp. Review must still
	// reject this old token; metadata alone is insufficient at confirmation.
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	write(path, "https://127.0.0.1/d")
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Review(s.Pending[0].ID, true, nil, commit); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	scan()
	s = scan()
	if len(s.Pending) != 1 {
		t.Fatal(s)
	}
	failure := errors.New("transaction failed")
	if _, err := w.Review(s.Pending[0].ID, false, nil, func(string, []task.Input) (int, error) { return 0, failure }); err != failure {
		t.Fatal(err)
	}
	if _, err := w.Review(s.Pending[0].ID, false, nil, func(hash string, in []task.Input) (int, error) {
		if len(in) != 0 {
			t.Fatal("ignored a file but created tasks")
		}
		seen[hash] = true
		return 0, nil
	}); err != nil || len(w.Status().Pending) > 0 {
		t.Fatal("failed review was not retryable", err)
	}
	if err := w.Configure("", false); err != nil {
		t.Fatal(err)
	}
	w = NewWatcher(app, check)
	n := lookups
	if scan().Enabled || len(scan().Pending) > 0 || lookups != n {
		t.Fatal("scanned when disabled")
	}
}

func TestPortingWatchTorrentAndInvalid(t *testing.T) {
	app, dir := t.TempDir(), t.TempDir()
	info, err := bencode.Marshal(metainfo.Info{Name: "test.bin", Length: 1, PieceLength: 16384, Pieces: bytes.Repeat([]byte{1}, 20)})
	if err != nil {
		t.Fatal(err)
	}
	mi := metainfo.MetaInfo{InfoBytes: info}
	var data bytes.Buffer
	if err = mi.Write(&data); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "real.torrent")
	for name, content := range map[string][]byte{
		"real.torrent": data.Bytes(), "broken.torrent": []byte("partial"), "bad.txt": {0xff},
		"many.txt": []byte(strings.Repeat("x", maxList+1)), "login.txt": []byte("http://user:pass@127.0.0.1/file"),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("https://127.0.0.1/x"), 0600); err != nil {
		t.Fatal(err)
	}
	// Some Windows accounts cannot create symbolic links.
	_ = os.Symlink(outside, filepath.Join(dir, "symlink.txt"))
	w := NewWatcher(app, func(string) (bool, error) { return false, nil })
	if err = w.Configure(dir, true); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	w.scan(t.Context(), now)
	w.scan(t.Context(), now.Add(watchInterval))
	s := w.Status()
	if len(s.Pending) != 1 || s.Pending[0].Kind != "torrent" || s.Invalid != 4 {
		t.Fatal(s)
	}
	n, err := w.Review(s.Pending[0].ID, true, bt.New(app).Import, func(hash string, in []task.Input) (int, error) {
		if len(in) != 1 || !in[0].StartPaused || in[0].URL != "torrent://"+mi.HashInfoBytes().HexString() {
			t.Fatal(in)
		}
		return 1, nil
	})
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, data.Bytes()) {
		t.Fatal("source modified")
	}
}
