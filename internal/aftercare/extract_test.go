package aftercare

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type zipEntry struct {
	name string
	mode fs.FileMode
	text string
}

func zipFixture(t *testing.T, entries ...zipEntry) (string, string) {
	t.Helper()
	var data bytes.Buffer
	w := zip.NewWriter(&data)
	for _, entry := range entries {
		h := &zip.FileHeader{Name: entry.name, Method: zip.Deflate}
		h.SetMode(entry.mode)
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = io.WriteString(f, entry.text); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	dir, name := t.TempDir(), "sample.ZIP"
	if err := os.WriteFile(filepath.Join(dir, name), data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return dir, name
}

func TestAftercareZip(t *testing.T) {
	dir, name := zipFixture(t, zipEntry{"目录/词典.txt", 0777, "内容"}, zipEntry{"目录/", fs.ModeDir, ""}, zipEntry{"empty", 0, ""})
	if err := Extract(t.Context(), dir, name, ""); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, name+Suffix, "目录", "词典.txt")
	if data, err := os.ReadFile(dest); err != nil || string(data) != "内容" {
		t.Fatalf("wrong file: %s, %v", data, err)
	}
	if err := os.WriteFile(dest, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Extract(t.Context(), dir, name, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("overwrite: %v", err)
	}
	if data, err := os.ReadFile(dest); err != nil || string(data) != "keep" {
		t.Fatalf("file changed: %s, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
		t.Fatal(err)
	}
}

func TestAftercareZipRejectsEntireArchive(t *testing.T) {
	for _, bad := range []zipEntry{
		{"../outside", 0, ""}, {"/absolute", 0, ""}, {`..\outside`, 0, ""}, {`C:/root`, 0, ""},
		{"sub/../../outside", 0, ""}, {"dir//file", 0, ""}, {"NUL.TXT", 0, ""}, {"file:ads", 0, ""},
		{"x./name", 0, ""}, {"link", fs.ModeSymlink, "../outside"}, {"socket", fs.ModeSocket, ""}, {"file\u202egnp.exe", 0, ""},
		{"docs/OK.txt", 0, ""}, {"docs/ok.txt", 0, ""}, {"docs", 0, ""}, {"docs/ok.txt/child", 0, ""},
		{strings.Repeat("data/", 33) + "file", 0, ""},
	} {
		dir, name := zipFixture(t, zipEntry{"docs/ok.txt", 0, "ok"}, bad)
		if err := Extract(t.Context(), dir, name, ""); err == nil {
			t.Fatalf("accepted %q", bad.name)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != name {
			t.Fatalf("%s: residue %v, %v", bad.name, entries, err)
		}
	}
}

func TestAftercareCorruptZipRollback(t *testing.T) {
	dir, name := zipFixture(t, zipEntry{"data/first.txt", 0, "test"}, zipEntry{"data/second.txt", 0, "will be corrupted"})
	path := filepath.Join(dir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	offset, err := zr.File[1].DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	data[offset] ^= 0xff
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Extract(t.Context(), dir, name, ""); err == nil {
		t.Fatal("accepted corrupted archive")
	}
	if _, err := os.Lstat(path + Suffix); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left partial archive")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("original archive changed: %v", err)
	}
}

func TestAftercareQuotasAndCleanup(t *testing.T) {
	for _, batch := range [][]member{
		{{name: "large", size: maxFile + 1}},
		{{name: "compressed", size: 3 << 20}},
		make([]member, maxEntries+1),
	} {
		if _, err := validate(batch, 512); !errors.Is(err, ErrLimit) {
			t.Fatal(err)
		}
	}
	total := []member{{name: "a", size: maxFile}, {name: "b", size: maxFile}, {name: "c", size: maxFile}, {name: "d", size: maxFile}, {name: "e", size: 1}}
	if _, err := validate(total, maxArchive); !errors.Is(err, ErrLimit) {
		t.Fatal(err)
	}
	dir := t.TempDir()
	base, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	for _, payload := range []string{"too long", ""} {
		batch := []member{
			{name: "nested/file", write: func(io.Writer) error { return nil }},
			{name: "other", size: 1, write: func(w io.Writer) error { _, err := io.WriteString(w, payload); return err }},
		}
		if err := publish(t.Context(), base, "output", 10, batch); err == nil {
			t.Fatal("accepted mismatched size")
		}
		if _, err := base.Lstat("output"); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("partial files left")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := publish(ctx, base, "cancelled", 10, []member{{name: "docs", dir: true}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestAftercareSevenZipOnlyUsesLiteralStdout(t *testing.T) {
	for ext, magic := range map[string]string{".7z": "7z\xbc\xaf\x27\x1c00", ".rar": "Rar!\x1a\x07\x00x", ".RAR": "Rar!\x1a\x07\x01\x00"} {
		dir := t.TempDir()
		path := filepath.Join(dir, "fixture"+ext)
		if err := os.WriteFile(path, []byte(magic), 0600); err != nil {
			t.Fatal(err)
		}
		if err := Extract(t.Context(), dir, filepath.Base(path), ""); !errors.Is(err, ErrMissing) {
			t.Fatal(err)
		}
		var streams []string
		run := func(_ context.Context, w io.Writer, args ...string) error {
			if !slices.Contains(args, "-spd") || !slices.Contains(args, "--") {
				t.Fatal(args)
			}
			var data string
			switch args[0] {
			case "l":
				data = "Path = data\r\nSize = 0\r\nAttributes = D\r\n\r\nPath = data/说明.txt\r\nSize = 3\r\nAttributes = A -rw-r--r--\r\nEncrypted = -\r\n\r\nPath = ok\r\nSize = 2\r\n"
			case "x":
				if !slices.Contains(args, "-so") || args[len(args)-2] != path {
					t.Fatal(args)
				}
				name := args[len(args)-1]
				streams = append(streams, name)
				data = map[string]string{"data/说明.txt": "abc", "ok": "ok"}[name]
			default:
				t.Fatal(args)
			}
			_, err := io.WriteString(w, data)
			return err
		}
		batch, err := sevenPlan(t.Context(), strings.NewReader(magic), path, run)
		if err != nil {
			t.Fatal(err)
		}
		base, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = publish(t.Context(), base, "out", 100, batch)
		base.Close()
		if err != nil || !slices.Equal(streams, []string{"data/说明.txt", "ok"}) {
			t.Fatalf("%v: %v", streams, err)
		}
	}
}

func TestAftercareSevenZipRejectsLinksAndAmbiguity(t *testing.T) {
	for _, bad := range []string{
		"Path = ../file", `Path = sub\..\file`, "Path = @list", "Path = *", "Path = -o", "Path = a\nPath = b",
		"Path = a\nSymbolic Link = target", "Path = b\nHard Link = target", "Path = c\nAttributes = A lrwxrwxrwx",
		"Path = a\nEncrypted = +", "Path = a\nAlternate Stream = +", "Path = a\nbroken",
	} {
		if _, _, err := parseMember(bad + "\nSize = 1"); !errors.Is(err, ErrUnsafe) {
			t.Fatalf("accepted %q", bad)
		}
	}
}
