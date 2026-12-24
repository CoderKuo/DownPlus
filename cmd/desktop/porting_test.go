package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/core"
	"downplus/internal/porting"
	"downplus/internal/storage"
)

func TestPortingDesktopLifecycle(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.New(store, nil, t.TempDir(), nil)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	defer m.Close()
	s := &TaskService{manager: m, shell: &desktopShell{}}
	s.shell.config.Store(&Settings{Directory: dir, Locale: "en-US"})
	stop, err := s.startPorting(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if state, err := s.WatchFolderStatus(); err != nil || state.Enabled || len(state.Pending) > 0 {
		t.Fatal(state, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "watch-folder.json")); !os.IsNotExist(err) {
		t.Fatal("startup changed settings")
	}
	if err := s.EnableWatchFolder(true); err == nil {
		t.Fatal("enabled without selection")
	}
	if _, err := s.ReviewWatched("random", true); err == nil {
		t.Fatal("accepted arbitrary id")
	}
	folder := t.TempDir()
	// The watcher stores the resolved path, including the on-disk case on Windows.
	wantFolder, err := filepath.EvalSymlinks(folder)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.porting.watch.Configure(folder, true); err != nil {
		t.Fatal(err)
	}
	if err := s.EnableWatchFolder(false); err != nil {
		t.Fatal(err)
	}
	if state, err := s.WatchFolderStatus(); err != nil || state.Enabled || state.Directory != wantFolder {
		t.Fatalf("watch status after disabling: %+v, err=%v; want directory %q", state, err, wantFolder)
	}
	if !strings.Contains(s.portingError(porting.ErrPrivate).Error(), "credentials") {
		t.Fatal("missing English error")
	}
	stop()
	stop()
	if err := s.EnableWatchFolder(true); err == nil {
		t.Fatal("restarted after shutdown")
	}
	if _, err := s.ExportMigration(t.Context(), "any"); err == nil {
		t.Fatal("opened dialog after shutdown")
	}
	if _, err := s.ImportMigration(t.Context()); err == nil {
		t.Fatal("opened dialog after shutdown")
	}
}
