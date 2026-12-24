package aftercare

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"testing"
)

func TestReaderZipDirectory(t *testing.T) {
	for _, last := range []string{"last.txt", "../unsafe", `folder\..\x`, "/root", "a\u202eb.exe", "dir/0.txt"} {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for i := range 259 {
			name := fmt.Sprintf("dir/%d.txt", i)
			if i == 258 {
				name = last
			}
			f, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.Write([]byte("hello")); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		entries, count, err := ArchiveDirectory("example.ZIP", buf.Bytes())
		if last != "last.txt" {
			if err == nil || count > 0 || len(entries) > 0 {
				t.Fatalf("did not check hidden entry %q", last)
			}
		} else if err != nil || count != 259 || len(entries) != 256 || entries[0].Name != "dir/0.txt" || entries[0].Size != 5 {
			t.Fatalf("invalid ZIP directory: %d/%d %v", len(entries), count, err)
		}
	}
}

func TestReaderTarDirectory(t *testing.T) {
	for _, flag := range []byte{tar.TypeReg, tar.TypeLink, tar.TypeSymlink, tar.TypeFifo} {
		var buf bytes.Buffer
		w := tar.NewWriter(&buf)
		if err := w.WriteHeader(&tar.Header{Name: "notes.txt", Typeflag: flag}); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		var packed bytes.Buffer
		z := gzip.NewWriter(&packed)
		if _, err := z.Write(buf.Bytes()); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		for name, data := range map[string][]byte{"doc.tar": buf.Bytes(), "doc.tar.gz": packed.Bytes(), "doc.tgz": packed.Bytes()} {
			entries, count, err := ArchiveDirectory(name, data)
			if flag == tar.TypeReg {
				if err != nil || count != 1 || entries[0].Name != "notes.txt" {
					t.Fatalf("failed to list %q: %v", name, err)
				}
			} else if err == nil {
				t.Fatalf("accepted tar entry type %q", flag)
			}
		}
	}
}
