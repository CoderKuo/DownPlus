package filecare

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestMeasureDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	for path, size := range map[string]int{"a.zip": 70000, "sub/b.ZIP": 9000, "sub/c.downplus": 100000, "empty": 0} {
		if err := os.WriteFile(filepath.Join(dir, path), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(dir, "a.zip"), filepath.Join(dir, "copy.zip")); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "outside.mp4"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink(outside, filepath.Join(dir, "other")) == nil
	r, err := MeasureDirectory(t.Context(), dir)
	if err != nil || len(r.Groups) != 3 || r.Links != 1 || r.Partial || linked && r.Skipped != 1 || len(r.Largest) != 4 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, group := range r.Groups {
		switch group.Extension {
		case ".zip":
			if group.Files != 2 || group.Bytes != 79000 || group.Allocated <= 0 {
				t.Fatal(group)
			}
		case ".downplus":
			if group.Bytes != 100000 {
				t.Fatal(group)
			}
		case "":
			if group.Bytes != 0 || group.Files != 1 {
				t.Fatal(group)
			}
		default:
			t.Fatal(group)
		}
	}
	for i, f := range r.Largest {
		if !filepath.IsLocal(f.Name) || i > 0 && r.Largest[i-1].Allocated < f.Allocated {
			t.Fatal(f)
		}
	}
	if r, err := measure(t.Context(), dir, 1); err != nil || !r.Partial {
		t.Fatal(r, err)
	}
}

func TestMeasureDirectoryErrors(t *testing.T) {
	dir := t.TempDir()
	for _, invalid := range []string{".", filepath.Join(dir, "missing"), filepath.VolumeName(dir) + string(filepath.Separator)} {
		if _, err := MeasureDirectory(t.Context(), invalid); err == nil {
			t.Fatal(invalid)
		}
	}
	if r, err := MeasureDirectory(t.Context(), dir); err != nil || len(r.Largest) != 0 || len(r.Groups) != 0 {
		t.Fatal(r, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := MeasureDirectory(ctx, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
