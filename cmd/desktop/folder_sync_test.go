package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderSyncDesktop(t *testing.T) {
	s := &TaskService{shell: &desktopShell{ctx: t.Context(), path: filepath.Join(t.TempDir(), "settings.json")}}
	s.shell.config.Store(&Settings{Locale: "en-US"})
	src, dst := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "x"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PreviewFolderSync("", src, dst, true); err == nil || !strings.Contains(err.Error(), "Invalid sync rule") {
		t.Fatal(err)
	}
	syncFolders.Lock()
	a := s.rememberSyncFolder(true, src)
	b := s.rememberSyncFolder(false, dst)
	syncFolders.Unlock()
	if err := s.SaveFolderSync(b.Token, a.Token, true, 0); err == nil {
		t.Fatal("reversed picker authorization")
	}
	if p, err := s.PreviewFolderSync("", a.Token, b.Token, true); err != nil || p.Files != 1 {
		t.Fatal(p, err)
	}
	if err := s.SaveFolderSync(a.Token, b.Token, true, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveFolderSync(a.Token, b.Token, true, 0); err == nil {
		t.Fatal("reused picker authorization")
	}
	rules, err := s.FolderSyncRules()
	if err != nil || len(rules) != 1 || rules[0].Source != src || rules[0].Target != dst {
		t.Fatal(rules, err)
	}
	if ran, err := s.TickFolderSync(); err != nil || ran {
		t.Fatal(ran, err)
	}
	id := rules[0].ID
	syncFolders.Lock()
	_, busy := s.RunFolderSync(id)
	ran, tickErr := s.TickFolderSync()
	syncFolders.Unlock()
	if busy == nil || ran || tickErr != nil {
		t.Fatal(busy, ran, tickErr)
	}
	if p, err := s.PreviewFolderSync(id, "", "", false); err != nil || p.Files != 1 {
		t.Fatal(p, err)
	}
	if _, err := os.Stat(filepath.Join(dst, "x")); !os.IsNotExist(err) {
		t.Fatal("unexpected copy")
	}
	if p, err := s.RunFolderSync(id); err != nil || p.Files != 1 {
		t.Fatal(p, err)
	}
	if err := s.ChangeFolderSync(id, 15, false); err != nil {
		t.Fatal(err)
	}
	if err := s.ChangeFolderSync(id, 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.RunFolderSync(id); err == nil {
		t.Fatal("ran removed rule")
	}
	if data, err := os.ReadFile(filepath.Join(dst, "x")); err != nil || string(data) != "data" {
		t.Fatal(string(data), err)
	}
}
