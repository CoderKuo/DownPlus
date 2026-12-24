package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSpaceWarningPersistenceAndBounds(t *testing.T) {
	dir := t.TempDir()
	s := &TaskService{shell: &desktopShell{path: filepath.Join(dir, "settings.json")}}
	if v, err := s.GetSpaceWarning(); err != nil || v.Threshold != 0 {
		t.Fatalf("default: %#v %v", v, err)
	}
	if err := s.SaveSpaceWarning(5 << 30); err != nil {
		t.Fatal(err)
	}
	if v, err := s.GetSpaceWarning(); err != nil || v.Threshold != 5<<30 {
		t.Fatalf("saved: %#v %v", v, err)
	}
	if err := s.SaveSpaceWarning(1 << 61); err == nil {
		t.Fatal("accepted oversized threshold")
	}
	if _, err := os.Stat(filepath.Join(dir, "space-warning.json")); err != nil {
		t.Fatal(err)
	}
}

func TestDiskSpaceExistingLocalDirectoryOnly(t *testing.T) {
	s := &TaskService{}
	got, err := s.DiskSpace(t.TempDir())
	if err != nil || got.Free == 0 || got.Total == 0 || got.Free > got.Total {
		t.Fatalf("space %#v: %v", got, err)
	}
	for _, path := range []string{"", `\\server\share`, "//server/share", filepath.Join(t.TempDir(), "missing")} {
		if _, err := s.DiskSpace(path); err == nil {
			t.Errorf("accepted %q", path)
		}
	}
}
