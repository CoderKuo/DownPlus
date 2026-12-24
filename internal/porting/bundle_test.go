package porting

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func portingFixture(t *testing.T) (task.Task, []task.Block) {
	t.Helper()
	x, err := task.New(task.Input{Directory: t.TempDir(), URL: "http://127.0.0.1/partial.bin", Mirrors: []string{"https://127.0.0.1/fallback?key=private"}})
	if err != nil {
		t.Fatal(err)
	}
	x.Status, x.Total, x.Downloaded, x.Error = task.Paused, task.BlockSize*2, 8, "private local description"
	x.Checkpoint.Resource = task.Resource{Effective: "https://127.0.0.1/?auth=private", ETag: `"auth-private"`, Modified: "private"}
	f, err := os.OpenFile(x.Partial(), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write([]byte("good")); err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteAt([]byte("bad!"), task.BlockSize); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	return x, []task.Block{{Index: 0, Length: 4, Hash: blake3.Sum256([]byte("good"))}, {Index: 1, Length: 4, Hash: blake3.Sum256([]byte("old!"))}}
}

func TestPortingBundlePrivacy(t *testing.T) {
	x, blocks := portingFixture(t)
	path := filepath.Join(t.TempDir(), "clean.dppart")
	report, err := Export(t.Context(), path, x, blocks)
	if err != nil || report.Blocks != 1 || report.Skipped != 1 || report.Bytes != 4 {
		t.Fatal(report, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{x.ID, filepath.Base(filepath.Dir(x.Directory)), "private", "bad!", "fallback", "downplus", "keyring"} {
		if bytes.Contains(data, []byte(s)) {
			t.Fatal("sensitive metadata or invalid block exported")
		}
	}
	for _, url := range []string{"http://user:pass@127.0.0.1/x", "http://127.0.0.1/x?sig=private", "https://127.0.0.1/x%3Ftoken%3Dprivate", "https://127.0.0.1/passkey/private/video", "http://127.0.0.1/playlist.m3u8", "sftp://127.0.0.1/file"} {
		bad := x
		bad.URL = url
		if _, err := metadata(bad); err == nil || strings.Contains(err.Error(), "private") {
			t.Fatal("unsafe address")
		}
		if _, err := (manifest{URL: url, Name: "ok", Total: 10}).task(x.Directory); err == nil {
			t.Fatal("unsafe import")
		}
	}
	for _, modify := range []func(*task.Task){
		func(v *task.Task) { v.Username = "name" }, func(v *task.Task) { v.HostKey = "key" },
		func(v *task.Task) { v.PluginID = "plugin" }, func(v *task.Task) { v.SourceURL = "http://127.0.0.1/share" },
		func(v *task.Task) { v.Status = task.Downloading }, func(v *task.Task) { v.Checkpoint.Conflict = true },
	} {
		bad := x
		modify(&bad)
		if _, err := metadata(bad); err == nil {
			t.Fatal("unsafe task")
		}
	}
}

func TestPortingBundleMalformedRollback(t *testing.T) {
	x, blocks := portingFixture(t)
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "test.dppart")
	if _, err := Export(t.Context(), path, x, blocks); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	start := len(magic) + 4 + int(binary.LittleEndian.Uint32(data[len(magic):]))
	for _, i := range []int{0, len(magic), start - 1, start, start + 4, len(data) - footerSize, len(data) - 1, len(data)} {
		damaged := bytes.Clone(data)
		if i == len(data) {
			damaged = damaged[:len(data)-1]
		} else {
			damaged[i] ^= 1
		}
		if err := os.WriteFile(path, damaged, 0600); err != nil {
			t.Fatal(err)
		}
		_, err := Import(t.Context(), path, dir, func(task.Task) error { return nil }, func(task.Task, []task.Block) error { t.Fatal("committed tampered data"); return nil })
		if err == nil || i == start && !errors.Is(err, ErrNoBlocks) {
			t.Fatal("corruption undetected", i, err)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) > 0 {
			t.Fatal(files, err)
		}
	}
	if _, err := (manifest{URL: x.URL, Name: "../out", Total: 5}).task(dir); err == nil {
		t.Fatal("unsafe target")
	}
	if validBlock(task.Block{Index: maxBlocks, Length: 1}, 0, -1) || validBlock(task.Block{Length: 1}, 1, 2) || validBlock(task.Block{Length: 3}, 0, 2) {
		t.Fatal("overlapping or out-of-bounds record")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	target := filepath.Join(dir, "cancel.dppart")
	if _, err := Export(ctx, target, x, blocks); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
