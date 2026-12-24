//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopShellOwnedFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mock.entry")
	data := []byte("mock")
	undo, err := switchOwnedFile(p, data, true)
	if err != nil || len(undo) != 1 {
		t.Fatal(err, len(undo))
	}
	if _, err := switchOwnedFile(p, []byte("different"), false); err == nil {
		t.Fatal("removed unowned file")
	}
	if err := undo.rollback(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("file should be gone", err)
	}
	if path := associatedTorrent("file:///tmp/test%20file.torrent"); path != "/tmp/test file.torrent" {
		t.Fatal(path)
	}
	if err := os.Symlink(filepath.Join(filepath.Dir(p), "absent"), p); err != nil {
		t.Fatal(err)
	}
	if _, err := switchOwnedFile(p, data, true); err == nil {
		t.Fatal("followed symlink")
	}
}
