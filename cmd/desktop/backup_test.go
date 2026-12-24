package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downplus/internal/automation"
	"downplus/internal/core"
	"downplus/internal/storage"
	"downplus/internal/task"
)

func backupService(t *testing.T) *TaskService {
	t.Helper()
	profile, dir := t.TempDir(), t.TempDir()
	store, err := storage.Open(filepath.Join(profile, "downplus.db"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := core.New(store, nil, dir, nil)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	sh := &desktopShell{ctx: t.Context(), manager: m, path: filepath.Join(profile, "shell.json")}
	sh.config.Store(&Settings{Directory: dir, Locale: "zh-CN", Concurrency: m.List().Concurrency})
	s := &TaskService{manager: m, shell: sh}
	stop, err := s.startAutomation(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return s
}

func TestBackupScheduleAndRetention(t *testing.T) {
	s := backupService(t)
	if s.ConfigureBackup(true, 1, 1) == nil || s.setBackupDirectory("relative") == nil {
		t.Fatal("must choose a local folder")
	}
	dir := t.TempDir()
	if err := s.setBackupDirectory(dir); err != nil {
		t.Fatal(err)
	}
	if s.ConfigureBackup(true, 2, 1) == nil || s.ConfigureBackup(true, 24, 0) == nil {
		t.Fatal("invalid policy")
	}
	if err := s.ConfigureBackup(true, 1, 1); err != nil {
		t.Fatal(err)
	}
	status, err := s.BackupStatus()
	if err != nil || !status.Enabled || status.Hours != 1 {
		t.Fatal(status, err)
	}
	due := time.UnixMilli(status.Next)
	run := func(at time.Time, expected bool) string {
		t.Helper()
		ok, err := s.runBackup(BackupLibrary{}, true, at)
		if ok != expected || err != nil {
			t.Fatal(ok, err)
		}
		p, err := s.BackupStatus()
		if err != nil {
			t.Fatal(err)
		}
		return filepath.Join(dir, p.File)
	}
	run(due.Add(-time.Millisecond), false)
	first := run(due, true)
	run(due, false)
	if err := os.WriteFile(first, []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	second := run(due.Add(time.Hour), true)
	third := run(due.Add(2*time.Hour), true)
	if _, err := os.Stat(second); !os.IsNotExist(err) {
		t.Fatal("did not prune old backup")
	}
	if b, err := os.ReadFile(first); err != nil || string(b) != "edited" {
		t.Fatal("removed externally changed file")
	}
	if _, err := os.Stat(third); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Rename(dir+"-moved", dir) })
	if _, err := s.runBackup(BackupLibrary{}, true, due.Add(3*time.Hour)); !errors.Is(err, errBackupWrite) {
		t.Fatal(err)
	}
	failed, _ := s.BackupStatus()
	if failed.Problem == "" || failed.Last != due.Add(2*time.Hour).UnixMilli() || failed.Next != due.Add(3*time.Hour+15*time.Minute).UnixMilli() {
		t.Fatal(failed)
	}
	if err := s.ConfigureBackup(false, 24, 7); err != nil {
		t.Fatal(err)
	}
	run(due.Add(24*time.Hour), false)
}

func TestBackupConcurrentCatchup(t *testing.T) {
	s := backupService(t)
	if err := s.setBackupDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.ConfigureBackup(true, 168, 7); err != nil {
		t.Fatal(err)
	}
	p, _ := s.BackupStatus()
	at := time.UnixMilli(p.Next).Add(20 * 24 * time.Hour)
	results := make(chan bool, 4)
	for range cap(results) {
		go func() {
			ok, err := s.runBackup(BackupLibrary{}, true, at)
			if err != nil {
				t.Error(err)
			}
			results <- ok
		}()
	}
	count := 0
	for range cap(results) {
		if <-results {
			count++
		}
	}
	files, err := os.ReadDir(p.Directory)
	if err != nil || count != 1 || len(files) != 1 {
		t.Fatal(count, files, err)
	}
	if err := s.setBackupDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	reset, _ := s.BackupStatus()
	if reset.Enabled || reset.Next != 0 || reset.File != "" {
		t.Fatal(reset)
	}
}

func TestBackupRoundTrip(t *testing.T) {
	s := backupService(t)
	if err := s.setBackupDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if err := s.manager.CreateBatch([]task.Input{{URL: "https://example.org/file.zip", StartPaused: true, Name: "named.zip", Mirrors: []string{"https://mirror.org/file?token=NOEXPORT"}}, {URL: "https://example.org/file.zip?signature=NOEXPORT", Name: "NOEXPORT.zip", StartPaused: true}, {URL: "https://example.org/token/NOEXPORT", StartPaused: true}}); err != nil {
		t.Fatal(err)
	}
	if err := s.manager.SetGlobalSpeedLimit(4096); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveAutomation(automation.Config{Rules: []automation.Rule{{Enabled: true, Name: "Example", Domain: "example.org", Action: automation.Action{Priority: 1}}}}); err != nil {
		t.Fatal(err)
	}
	lib := BackupLibrary{Tags: []BackupLabel{{"tag", "工作", "#008477"}}, Marks: map[string]BackupMark{}}
	for _, item := range s.List().Tasks {
		lib.Marks[item.ID] = BackupMark{Tags: []string{"tag"}, Favorite: true}
	}
	if ok, err := s.RunBackup(lib, false); !ok || err != nil {
		t.Fatal(err)
	}
	p, _ := s.BackupStatus()
	path := filepath.Join(p.Directory, p.File)
	b, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(b, []byte(`"version": 1`)) || bytes.Contains(b, []byte("NOEXPORT")) {
		t.Fatal("private task data or wrong format", err)
	}
	other := backupService(t)
	preview, err := other.previewBackup(path)
	if err != nil || preview.Tasks != 3 || preview.Eligible != 1 || preview.Rules != 1 || preview.Labels != 1 {
		t.Fatal(preview, err)
	}
	if _, err := other.ImportBackup("unknown", true, true); err == nil {
		t.Fatal("accepted unknown selection")
	}
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := other.ImportBackup(preview.Token, true, true)
	if result.Added != 1 || result.Skipped != 2 || result.Warning != "" || err != nil {
		t.Fatal(result, err)
	}
	one := other.List().Tasks[0]
	if one.Status != task.Paused || one.Name != "named.zip" || one.Directory != other.shell.current().Directory || !result.Library.Marks[one.ID].Favorite || other.manager.RegularSpeedLimit() != 4096 {
		t.Fatal(one, result)
	}
	view, err := other.GetAutomation()
	if err != nil || len(view.Config.Rules) != 1 || view.Config.Rules[0].Enabled {
		t.Fatal(view, err)
	}
	if _, err := other.ImportBackup(preview.Token, false, false); err == nil {
		t.Fatal("reused selection")
	}
	if _, err := other.previewBackup(path); err == nil {
		t.Fatal("accepted corrupt file")
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	preview, err = other.previewBackup(path)
	if err != nil {
		t.Fatal(err)
	}
	result, err = other.ImportBackup(preview.Token, false, true)
	view, _ = other.GetAutomation()
	if err != nil || result.Added != 0 || len(view.Config.Rules) != 1 || len(other.List().Tasks) != 1 {
		t.Fatal(result, err)
	}
	for _, mutant := range [][]byte{bytes.Replace(b, []byte("named.zip"), []byte("altered.zip"), 1), bytes.Replace(b, []byte(`"version": 1`), []byte(`"version": 2`), 1), append(b, '{', '}')} {
		if _, err := decodeBackup(mutant, p.Directory); err == nil {
			t.Fatal("accepted invalid content")
		}
	}
	data, err := decodeBackup(b, p.Directory)
	if err != nil {
		t.Fatal(err)
	}
	data.Tasks[0].Name = "../unsafe"
	data.Tasks[0].URL = "https://example.org/file.zip"
	bad, _ := encodeBackup(data)
	if _, err := decodeBackup(bad, p.Directory); err == nil {
		t.Fatal("accepted unsafe task name with valid checksum")
	}
}
