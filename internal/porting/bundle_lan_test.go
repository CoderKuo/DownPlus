package porting

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func lanBundleFixture(t *testing.T) (task.Task, []task.Block) {
	t.Helper()
	x, blocks := portingFixture(t)
	x.URL, x.Mirrors, x.Checkpoint.Resource = "https://example.test/partial.bin", nil, task.Resource{}
	blocks[1].Hash = blake3.Sum256([]byte("bad!"))
	return x, blocks
}

func TestLANBundleSourcePolicy(t *testing.T) {
	x, blocks := lanBundleFixture(t)
	path := filepath.Join(t.TempDir(), "bundle.dppart")
	for _, raw := range []string{
		"https://user:pass@example.test/file", "https://example.test/file?key=value", "https://example.test/%74oken/file",
		"http://localhost/file", "http://host.local./file", "https://printer.lan/file", "http://server/file",
		"http://127.0.0.1/file", "http://127.1/file", "http://2130706433/file", "http://0x7f.0x1/file",
		"http://10.0.0.1/file", "http://172.16.1.1/file", "http://192.168.0.1/file", "http://169.254.0.1/file",
		"http://100.64.0.1/file", "http://[::1]/file", "http://[fd00::1]/file", "http://[::ffff:127.0.0.1]/file",
	} {
		bad := x
		bad.URL = raw
		if _, err := ExportLAN(t.Context(), path, bad, blocks); !errors.Is(err, ErrPrivate) {
			t.Errorf("accepted source %q: %v", raw, err)
		}
	}
	for _, change := range []func(*task.Task){
		func(v *task.Task) { v.Username = "user" },
		func(v *task.Task) { v.Name = "file token=value.bin" },
		func(v *task.Task) { v.Checkpoint.Resource.ETag = `"token-value"` },
		func(v *task.Task) { v.HostKey = "key" },
		func(v *task.Task) { v.SourceURL = "https://example.test/share" },
		func(v *task.Task) { v.PluginID = "plugin" },
		func(v *task.Task) { v.Mirrors = []string{"https://example.test/file?sig=value"} },
		func(v *task.Task) { v.Mirrors = []string{"https://192.168.0.5/file"} },
		func(v *task.Task) { v.Checkpoint.Resource.Effective = "https://example.test/file?sig=value" },
	} {
		bad := x
		change(&bad)
		if _, err := ExportLAN(t.Context(), path, bad, blocks); !errors.Is(err, ErrPrivate) {
			t.Fatalf("sensitive task: %v", err)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created a rejected bundle", err)
	}
}

func TestLANBundlePreviewReadOnly(t *testing.T) {
	x, blocks := lanBundleFixture(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "bundle.dppart")
	want, err := ExportLAN(t.Context(), path, x, blocks)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := PreviewLAN(t.Context(), path); err != nil || got != want || got.Bytes != 8 || got.Blocks != 2 {
		t.Fatal(got, err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(data, after) {
		t.Fatal("preview modified bundle", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := PreviewLAN(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	start := len(magic) + 4 + int(binary.LittleEndian.Uint32(data[len(magic):]))
	for _, offset := range []int{start, start + 7, len(data) - 1} {
		bad := bytes.Clone(data)
		bad[offset] ^= 1
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := PreviewLAN(t.Context(), path); !errors.Is(err, ErrInvalid) || got != (Report{}) {
			t.Fatal(offset, got, err)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
}
