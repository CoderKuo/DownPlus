package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downplus/internal/engine/bt"
)

func TestTorrentMakerDesktopLifecycle(t *testing.T) {
	s := &TaskService{}
	m := &s.maker
	defer m.close()
	if s.TorrentMakerStatus().Phase != "idle" || m.ownsMagnet("") {
		t.Fatal("unexpected initial state")
	}
	path := filepath.Join(t.TempDir(), "sample.bin")
	if err := os.WriteFile(path, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	choice, err := bt.SelectTorrentSource(path, false)
	if err != nil {
		t.Fatal(err)
	}
	m.choice = choice
	if _, err := m.beginDialog(path); err == nil {
		t.Fatal("accepted path in place of picker token")
	}
	if _, err := m.beginDialog(choice.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.beginDialog(""); err == nil {
		t.Fatal("opened two native dialogs")
	}
	if !makerDialogCancelled("", nil) || !makerDialogCancelled("", errors.New("cancelled by user")) || makerDialogCancelled("", os.ErrPermission) {
		t.Fatal("picker cancellation not distinguished from failure")
	}
	m.endDialog()
	got, err := m.beginDialog(choice.ID)
	if err != nil || got != choice {
		t.Fatal("cancel consumed selection", err)
	}
	out := filepath.Join(t.TempDir(), "result.torrent")
	e := bt.New(t.TempDir())
	initial, err := m.start(e, choice, out, bt.MakerOptions{})
	m.endDialog()
	if err != nil || initial.ID != choice.ID || initial.Phase != "scanning" {
		t.Fatal(initial, err)
	}
	if _, err := m.start(e, choice, out, bt.MakerOptions{}); err == nil {
		t.Fatal("reused token")
	}
	if _, err := s.TorrentMakerStop("stale"); err == nil {
		t.Fatal("stale stop accepted")
	}
	m.mu.Lock()
	done := m.done
	m.mu.Unlock()
	if done != nil {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("worker didn't finish")
		}
	}
	p := s.TorrentMakerStatus()
	if p.Phase != "done" || p.Output != "result.torrent" || p.Size != 7 || p.Magnet == "" || !m.ownsMagnet(linkList(p.Magnet, false)) || m.ownsMagnet(p.Magnet+"&dn=another") {
		t.Fatal(p)
	}
	if stopped, err := s.TorrentMakerStop(choice.ID); err != nil || stopped != p {
		t.Fatal("late stop destroyed result", stopped, err)
	}
	for _, value := range []any{choice, p} {
		encoded, err := json.Marshal(value)
		if err != nil || strings.Contains(string(encoded), t.Name()) || strings.Contains(string(encoded), `\\`) || strings.Contains(string(encoded), "/") {
			t.Fatal("exposed a native path", string(encoded), err)
		}
	}
	m.close()
	if _, err := m.beginDialog(""); err == nil {
		t.Fatal("accepted a new job after shutdown")
	}
}

func TestTorrentMakerDesktopStopJoinsWorker(t *testing.T) {
	for _, action := range []string{"stop", "exit"} {
		t.Run(action, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "source.bin")
			f, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := f.Truncate(16 << 20); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			choice, err := bt.SelectTorrentSource(path, false)
			if err != nil {
				t.Fatal(err)
			}
			s := &TaskService{}
			m := &s.maker
			defer m.close()
			m.choice = choice
			out := filepath.Join(t.TempDir(), "cancel.torrent")
			if _, err := m.start(bt.New(t.TempDir()), choice, out, bt.MakerOptions{}); err != nil {
				t.Fatal(err)
			}
			if action == "stop" {
				if _, err := s.TorrentMakerStop(choice.ID); err != nil {
					t.Fatal(err)
				}
			} else {
				m.close()
			}
			p := s.TorrentMakerStatus()
			if p.Phase != "cancelled" || m.done != nil || m.cancel != nil {
				t.Fatal(p)
			}
			if _, err := os.Lstat(out); !os.IsNotExist(err) {
				t.Fatal("cancel left output", err)
			}
			if st, err := os.Stat(path); err != nil || st.Size() != 16<<20 {
				t.Fatal("lost source", err)
			}
		})
	}
}
