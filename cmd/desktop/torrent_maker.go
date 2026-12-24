package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"

	"downplus/internal/engine/bt"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// An active job belongs to the desktop, not a particular toolbox render. It
// never enters the scheduler: the original files are not managed downloads.
type torrentMakerState struct {
	mu     sync.Mutex
	closed bool
	dialog bool
	choice *bt.MakerSelection
	status bt.MakerStatus
	cancel context.CancelFunc
	done   chan struct{}
}

var errMakerUnavailable = errors.New("torrent maker unavailable or selection expired")

// Never hold the job lock across a native dialog. Closing the app must be able
// to cancel the worker even if a picker hasn't returned yet.
func (m *torrentMakerState) beginDialog(id string) (*bt.MakerSelection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.dialog || m.done != nil || (id != "" && (m.choice == nil || m.choice.ID != id)) {
		return nil, errMakerUnavailable
	}
	m.dialog = true
	return m.choice, nil
}

func (m *torrentMakerState) endDialog() {
	m.mu.Lock()
	m.dialog = false
	m.mu.Unlock()
}

// Windows returns a private Wails error on cancel, unlike the empty result
// on other platforms. A dismissed dialog must not consume the source token.
func makerDialogCancelled(path string, err error) bool {
	return path == "" && (err == nil || errors.Is(err, context.Canceled) || err.Error() == "cancelled by user")
}

func (m *torrentMakerState) ownsMagnet(link string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return link != "" && m.status.Magnet == link
}

func (s *TaskService) TorrentMakerPick(folder bool) (*bt.MakerSelection, error) {
	m := &s.maker
	if s.app == nil {
		return nil, errMakerUnavailable
	}
	if _, err := m.beginDialog(""); err != nil {
		return nil, err
	}
	defer m.endDialog()
	path, err := s.app.Dialog.OpenFile().AttachToWindow(s.window).CanChooseDirectories(folder).CanChooseFiles(!folder).PromptForSingleSelection()
	if makerDialogCancelled(path, err) {
		return nil, nil
	}
	if err != nil {
		return nil, errMakerUnavailable
	}
	choice, err := bt.SelectTorrentSource(path, folder)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errMakerUnavailable
	}
	m.choice = choice
	return choice, nil
}

func (s *TaskService) TorrentMakerStart(id, trackers string, seed bool) (*bt.MakerStatus, error) {
	if id == "" || s.app == nil || s.runtime == nil || s.runtime.BT == nil || s.shell == nil {
		return nil, errMakerUnavailable
	}
	m := &s.maker
	choice, err := m.beginDialog(id)
	if err != nil {
		return nil, err
	}
	defer m.endDialog()
	settings := s.shell.current()
	opts, err := bt.NewMakerOptions(trackers, seed, settings.UploadLimit, settings.SeedRatio)
	if err != nil {
		return nil, err
	}
	title := settings.text("另存种子文件", "Save torrent as")
	if seed {
		title = settings.text("保存种子并立即共享源文件", "Save torrent and start sharing the source")
	}
	dlg := s.app.Dialog.SaveFileWithOptions(&application.SaveFileDialogOptions{
		Window: s.window, Title: title, Filename: choice.Name + ".torrent", CanCreateDirectories: true,
		Filters: []application.FileFilter{{DisplayName: "BitTorrent", Pattern: "*.torrent"}},
	})
	path, err := dlg.PromptForSingleSelection()
	if makerDialogCancelled(path, err) {
		return nil, nil
	}
	if err != nil {
		return nil, errMakerUnavailable
	}
	if !strings.EqualFold(filepath.Ext(path), ".torrent") {
		path += ".torrent"
	}
	return m.start(s.runtime.BT, choice, path, opts)
}

func (m *torrentMakerState) start(e *bt.Engine, choice *bt.MakerSelection, output string, opts bt.MakerOptions) (*bt.MakerStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed || m.done != nil || choice == nil || m.choice != choice {
		return nil, errMakerUnavailable
	}
	initial := choice.Initial()
	ctx, cancel := context.WithCancel(context.Background())
	m.choice, m.status, m.cancel, m.done = nil, initial, cancel, make(chan struct{})
	go func() {
		result := e.MakeTorrent(ctx, choice, output, opts, func(status bt.MakerStatus) {
			m.mu.Lock()
			m.status = status
			m.mu.Unlock()
		})
		cancel()
		m.mu.Lock()
		m.status, m.cancel = result, nil
		close(m.done)
		m.done = nil
		m.mu.Unlock()
	}()
	return &initial, nil
}

func (s *TaskService) TorrentMakerStatus() bt.MakerStatus {
	m := &s.maker
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.status.ID == "" {
		return bt.MakerStatus{Phase: "idle"}
	}
	return m.status
}

func (s *TaskService) TorrentMakerStop(id string) (bt.MakerStatus, error) {
	m := &s.maker
	m.mu.Lock()
	if id == "" || id != m.status.ID || m.closed {
		m.mu.Unlock()
		return bt.MakerStatus{}, errMakerUnavailable
	}
	done := m.done
	if done != nil {
		m.cancel()
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
	return s.TorrentMakerStatus(), nil
}

func (m *torrentMakerState) close() {
	m.mu.Lock()
	m.closed, m.choice = true, nil
	done := m.done
	if done != nil {
		m.cancel()
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
}
