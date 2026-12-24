package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"downplus/internal/core"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func TestLibraryDesktopJobLifecycle(t *testing.T) {
	s := &TaskService{manager: &core.Manager{}}
	ctx, finish, err := s.beginLibraryJob()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.VerifyCompletedFiles(nil); err == nil {
		t.Fatal("overlapping job")
	}
	if !s.CancelFileCareScan() || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("did not cancel current job")
	}
	finish()
	if s.CancelFileCareScan() {
		t.Fatal("kept stale cancel handler")
	}
	ctx, finish, err = s.beginLibraryJob()
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	s.closeFileCare()
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("close did not cancel work")
	}
	if _, err := s.MoveCompletedFiles(nil, ""); err == nil {
		t.Fatal("accepted operation after close")
	}
}

func TestLibraryDesktopRoundTrip(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("content")
	item, err := task.New(task.Input{Directory: dir, URL: "https://example.test/download?secret=private", Name: "data.txt", ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256(data))})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(item.Path(), data, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(item.Path())
	if err != nil {
		t.Fatal(err)
	}
	item.Status, item.Downloaded, item.Total = task.Completed, info.Size(), info.Size()
	item.Checkpoint = task.Checkpoint{Sealed: true, ModTime: info.ModTime().UnixNano()}
	if err := db.Save(item, task.Block{Length: info.Size(), Hash: blake3.Sum256(data)}); err != nil {
		t.Fatal(err)
	}
	m, err := core.New(db, nil, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	s := &TaskService{manager: m}
	files, err := s.ListLibraryFiles()
	if err != nil || len(files) != 1 || files[0].State != "ready" {
		t.Fatal(files, err)
	}
	payload, err := json.Marshal(files)
	if err != nil || strings.Contains(string(payload), "secret") || !strings.Contains(string(payload), `"revision":1`) {
		t.Fatal(string(payload), err)
	}
	refs := []core.LibraryRef{files[0].LibraryRef}
	if rows, err := s.VerifyCompletedFiles(refs); err != nil || rows[0].Code != "verified" {
		t.Fatal(rows, err)
	}
	if rows, err := s.MoveCompletedFiles(refs, target); err != nil || rows[0].Code != "moved" {
		t.Fatal(rows, err)
	}
	refs[0].Revision++
	if err := os.Rename(filepath.Join(target, item.Name), filepath.Join(dir, "new.txt")); err != nil {
		t.Fatal(err)
	}
	search, err := s.FindMissingFiles(refs, dir)
	if err != nil || len(search.Items) != 1 || len(search.Items[0].Matches) != 1 || search.Items[0].Matches[0] != "new.txt" {
		t.Fatal(search, err)
	}
	picks := []core.LibraryRecovery{{ID: item.ID, Revision: refs[0].Revision, Relative: "new.txt"}}
	if rows, err := s.RecoverCompletedFiles(picks, dir); err != nil || rows[0].Code != "recovered" {
		t.Fatal(rows, err)
	}
}
