package bt

import (
	"bytes"
	"context"
	"encoding/base32"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"

	"downplus/internal/task"
)

func TestImportCacheAndRedaction(t *testing.T) {
	app := t.TempDir()
	e := isolated(app)
	e.newClient = func(*torrent.ClientConfig) (*torrent.Client, error) {
		t.Fatal("unexpected network use")
		return nil, nil
	}
	mi := meta(t, metainfo.Info{Name: "单文件.bin", PieceLength: 16384, Length: 1, Pieces: bytes.Repeat([]byte{1}, 20)})
	mi.AnnounceList = metainfo.AnnounceList{{"https://user:pass@127.0.0.1:443/token/announce?passkey=x", "https://127.0.0.1:443/secret", "file:///tmp/no"}, {"udp://127.0.0.1:6969/announce?x=y"}}
	path := fixture(t, t.TempDir(), mi)
	original, err := os.ReadFile(path)
	must(t, err)
	for range 2 {
		address, err := e.Import(path)
		must(t, err)
		if address != "torrent://"+mi.HashInfoBytes().HexString() {
			t.Fatal(address)
		}
	}
	must(t, os.Remove(path))
	hash := mi.HashInfoBytes()
	b32 := strings.ToLower(base32.StdEncoding.EncodeToString(hash[:]))
	for _, input := range []string{"torrent://" + hash.HexString(), hash.HexString(), b32, "magnet:?xt=URN:BTIH:" + b32} {
		view, err := e.Inspect(t.Context(), input)
		must(t, err)
		if view.Hash != hash.HexString() || view.Name != "单文件.bin" || len(view.Files) != 1 || view.Files[0].Path != view.Name || !slices.Equal(view.Trackers, []string{"https://127.0.0.1:443", "udp://127.0.0.1:6969"}) {
			t.Fatal(view)
		}
	}
	cached := filepath.Join(app, "torrents", hash.HexString()+".torrent")
	copied, err := os.ReadFile(cached)
	must(t, err)
	if !bytes.Equal(copied, original) {
		t.Fatal("import re-encoded original bytes")
	}
	other := meta(t, metainfo.Info{Name: "other", PieceLength: 16384})
	var buf bytes.Buffer
	must(t, other.Write(&buf))
	must(t, os.WriteFile(cached, buf.Bytes(), 0600))
	if _, err = e.Inspect(t.Context(), hash.HexString()); err != wrongHash {
		t.Fatal(err)
	}
	if _, err = e.Import(fixture(t, t.TempDir(), mi)); err != wrongHash {
		t.Fatal("unrelated cache overwritten", err)
	}
}

func TestRejectInvalidInputs(t *testing.T) {
	app := t.TempDir()
	e := isolated(app)
	for _, raw := range []string{"", "bad", "torrent://" + strings.Repeat("a", 40) + "/../a", "magnet:?xt=urn:btih:" + strings.Repeat("0", 40), "magnet:?xt=urn:btih:" + strings.Repeat("a", 40) + "&xt=urn:btih:" + strings.Repeat("b", 40), "https://127.0.0.1/abc"} {
		if _, err := parseSource(raw); err == nil {
			t.Error(raw)
		}
	}
	name := filepath.Join(t.TempDir(), "invalid.torrent")
	must(t, os.WriteFile(name, []byte("not a torrent"), 0600))
	if _, err := e.Import(name); err == nil {
		t.Fatal("malformed file accepted")
	}
	must(t, os.Truncate(name, maxMetadata+1))
	if _, err := e.Import(name); err == nil {
		t.Fatal("oversized file accepted")
	}
	if _, err := e.Import(filepath.Dir(name)); err == nil {
		t.Fatal("directory accepted")
	}
	for _, parts := range [][]string{{"..", "victim"}, {"."}, {"/tmp"}, {`C:\temp`}, {`a\b`}, {"a/b"}, {"NUL.txt"}, {"COM1"}, {"a:stream"}, {"a."}, {"file "}, {""}, {"x\x01"}} {
		mi := meta(t, metainfo.Info{Name: "root", PieceLength: 16384, Files: []metainfo.FileInfo{{Path: parts}}})
		if _, err := e.Import(fixture(t, t.TempDir(), mi)); err != badPath {
			t.Errorf("%q: %v", parts, err)
		}
	}
	for _, info := range []metainfo.Info{
		{Name: "..", PieceLength: 16384},
		{Name: "file", NameUtf8: "..", PieceLength: 16384},
		{Name: "file", PieceLength: 1, Length: -1},
		{Name: "file", PieceLength: 1, Length: 1},
		{Name: "file", PieceLength: 1, Length: 1, Pieces: []byte("short")},
		{Name: "root", PieceLength: 2, Files: []metainfo.FileInfo{{Path: []string{"a"}, PathUtf8: []string{".."}}}},
		{Name: "root", PieceLength: 2, Files: []metainfo.FileInfo{{Path: []string{"a"}, ExtendedFileAttrs: metainfo.ExtendedFileAttrs{Attr: "l", SymlinkPath: []string{"x"}}}}},
		{Name: "root", PieceLength: 2, Files: []metainfo.FileInfo{{Path: []string{"a"}}, {Path: []string{"A"}}}},
		{Name: "root", PieceLength: 2, Files: []metainfo.FileInfo{{Path: []string{"a"}}, {Path: []string{"A", "b"}}}},
		{Name: "root", PieceLength: 2, Files: []metainfo.FileInfo{{Path: []string{"a", "b"}}, {Path: []string{"A"}}}},
	} {
		if _, err := describe(meta(t, info)); err == nil {
			t.Error(info)
		}
	}
	files, err := os.ReadDir(app)
	must(t, err)
	if len(files) > 0 {
		t.Fatalf("cache populated by rejected import: %v", files)
	}
}

func TestMetadataCancellationAndConfig(t *testing.T) {
	cfg := clientConfig(task.Task{Input: task.Input{Seed: true, UploadLimit: 1024, MaxConnections: 4}}, false)
	if cfg.NoDHT || cfg.DisablePEX || cfg.NoUpload || !cfg.Seed || cfg.UploadRateLimiter.Limit() != 1024 || cfg.EstablishedConnsPerTorrent != 4 {
		t.Fatal("missing production BT features")
	}
	cfg = clientConfig(task.Task{}, true)
	if !cfg.NoDHT || !cfg.DisablePEX || !cfg.NoUpload {
		t.Fatal("private torrent discovery enabled")
	}
	e := isolated(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := e.Inspect(ctx, strings.Repeat("a", 40)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := e.Inspect(t.Context(), "torrent://"+strings.Repeat("a", 40)); err == nil {
		t.Fatal("missing local cache used network")
	}
}
