package remote

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"downplus/internal/core"
	"downplus/internal/engine"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/zeebo/blake3"
)

func openManager(t *testing.T, dir string, e *Engine) (*core.Manager, *storage.Store) {
	t.Helper()
	store, err := storage.Open(filepath.Join(dir, "remote.db"))
	if err != nil {
		t.Fatal(err)
	}
	router := engine.Router{"ftp": e, "ftps": e, "sftp": e}
	m, err := core.New(store, router, dir, nil)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	return m, store
}

func waitStatus(t *testing.T, m *core.Manager, id string, want task.Status) task.Task {
	t.Helper()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		item, err := m.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		if item.Status == want && item.Downloaded > 0 {
			return item
		}
		if item.Status == task.Failed || item.Status == task.NeedsAction || item.Status == task.Completed {
			t.Fatalf("wanted %s; got %s: %s", want, item.Status, item.Error)
		}
		select {
		case <-timer.C:
			t.Fatalf("waiting for %s; last status %s: %s", want, item.Status, item.Error)
		case <-tick.C:
		}
	}
}

func TestManagerPauseRestartResume(t *testing.T) {
	data := payload(700 << 10)
	for _, scheme := range []string{"ftp", "ftps", "sftp"} {
		t.Run(scheme, func(t *testing.T) {
			dir := t.TempDir()
			e := New()
			in := task.Input{SpeedLimit: 96 << 10, ExpectedSHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
			var ftp *ftpFixture
			if scheme == "sftp" {
				srv := newSFTP(t, data)
				in.URL, in.Username, in.HostKey = srv.raw, "Alice", srv.pin
			} else {
				ftp = &ftpFixture{data: data}
				if scheme == "ftps" {
					ftp.config, e.roots = testTLS(t)
					in.Username = "Alice"
				}
				in.URL = ftp.start(t)
				if in.Username != "" {
					if err := SetPassword(in.URL, in.Username, testPassword); err != nil {
						t.Fatal(err)
					}
				}
			}
			m, _ := openManager(t, dir, e)
			if err := m.Create(in); err != nil {
				t.Fatal(err)
			}
			id := m.List().Tasks[0].ID
			waitStatus(t, m, id, task.Downloading)
			if err := m.Pause(id); err != nil {
				t.Fatal(err)
			}
			paused := waitStatus(t, m, id, task.Paused)
			if err := m.Close(); err != nil {
				t.Fatal(err)
			}
			n := paused.Downloaded
			if n <= 0 || n >= int64(len(data)) {
				t.Fatalf("wrong pause offset %d", n)
			}
			checkData(t, paused.Partial(), data[:n])
			notPublished(t, paused)
			dbBytes, err := os.ReadFile(filepath.Join(dir, "remote.db"))
			if err != nil || bytes.Contains(dbBytes, []byte(testPassword)) {
				t.Fatalf("failed database credential check: %v", err)
			}
			m, store := openManager(t, dir, &Engine{roots: e.roots})
			restored := waitStatus(t, m, id, task.Paused)
			if restored.Downloaded != n || restored.Total != int64(len(data)) || restored.URL != in.URL || restored.Username != in.Username || restored.HostKey != in.HostKey {
				t.Fatal("lost remote task metadata on reopen")
			}
			blocks, err := store.Blocks(id)
			if err != nil || len(blocks) != 1 || blocks[0].Length != n || blocks[0].Hash != blake3.Sum256(data[:n]) {
				t.Fatalf("checkpoint after reload: %v %v", blocks, err)
			}
			if err := m.SetSpeedLimit(id, 0); err != nil {
				t.Fatal(err)
			}
			if err := m.Resume(id); err != nil {
				t.Fatal(err)
			}
			final := waitStatus(t, m, id, task.Completed)
			if final.SHA256 != in.ExpectedSHA256 || final.Downloaded != int64(len(data)) || !final.Checkpoint.Sealed || ftp != nil && !ftp.sawOffset(n) {
				t.Fatal("resume or whole-file verification failed")
			}
			checkData(t, final.Path(), data)
			if _, err := os.Stat(final.Partial()); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected remaining temporary file: %v", err)
			}
		})
	}
}
