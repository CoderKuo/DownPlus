package main

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"downplus/internal/core"
	"downplus/internal/engine"
	"downplus/internal/storage"
	"downplus/internal/task"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func TestCompactWindowLifecycle(t *testing.T) {
	var c compactState
	screen := &application.Screen{WorkArea: application.Rect{X: -1440, Width: 1440, Height: 900}}
	opt := floatingOptions(Settings{Locale: "en-US"}, screen)
	if opt.Screen != screen || opt.InitialPosition != application.WindowXY || opt.X < 0 || opt.X+opt.Width > screen.WorkArea.Width || opt.Y < 48 {
		t.Fatal("initial placement must stay inside the main display's work area and clear the title bar")
	}
	if !opt.Frameless || !opt.AlwaysOnTop || !opt.DisableResize || opt.Hidden || opt.EnableFileDrop || opt.URL != "/?window=floating" || opt.Width >= 400 || opt.Height >= 200 {
		t.Fatal("floating WebView must open as a small, pinned panel without native file import")
	}
	// NewWindow, unlike WindowManager.NewWithOptions, does not create a native
	// WebView. Exercise Wails' real hook ordering, stopping just before OS calls.
	main := application.NewWindow(application.WebviewWindowOptions{})
	closeID := events.Common.WindowClosing
	cancel := func(e *application.WindowEvent) { e.Cancel() }
	tray := main.RegisterHook(closeID, cancel)
	created := 0
	create := func() *application.WebviewWindow {
		created++
		return application.NewWindow(opt)
	}
	panel, err := c.open(main, create)
	if err != nil || panel == nil || panel == main {
		t.Fatalf("open: %v", err)
	}
	main.HandleWindowEvent(uint(closeID))
	if next, err := c.open(main, create); err != nil || next != panel || created != 1 || c.closing.Load() {
		t.Fatalf("tray hide must keep the same panel: %v", err)
	}
	panel.RegisterHook(closeID, cancel)
	panel.HandleWindowEvent(uint(closeID))
	if c.panel.Load() != nil || c.closing.Load() {
		t.Fatal("closing the panel should only release the panel")
	}
	second, err := c.open(main, create)
	if err != nil || second == panel || created != 2 {
		t.Fatalf("re-open: %v", err)
	}
	panel.HandleWindowEvent(uint(closeID))
	if c.panel.Load() != second {
		t.Fatal("a late notification from the previous panel cleared the new one")
	}
	tray()
	main.RegisterHook(closeID, cancel)
	main.HandleWindowEvent(uint(closeID))
	if _, err = c.open(main, create); !errors.Is(err, errCompactUnavailable) || created != 2 {
		t.Fatal("a real main-window close must prevent further windows")
	}
}

func TestCompactProgressWhileMainHidden(t *testing.T) {
	var c compactState
	calls := 0
	read := func() FloatingSummary {
		return c.meters.read(func() core.Snapshot {
			calls++
			return core.Snapshot{Sequence: 8, Tasks: []task.Task{
				{ID: "a", Status: task.Downloading, Downloaded: 10, Total: 100, Speed: 22, UploadSpeed: 2},
				{ID: "b", Status: task.Downloading, Downloaded: 20, Total: 50, Speed: 11},
				{ID: "c", Status: task.Seeding, Downloaded: 100, Total: 100, Speed: 90, UploadSpeed: 4},
				{ID: "d", Status: task.Paused, Speed: 400},
				{ID: "e", Status: task.Downloading, Trashed: true, Speed: 500},
			}}
		})
	}
	c.progress(core.Delta{Sequence: 7}) // startup before any panel exists
	if got := read(); got != (FloatingSummary{Active: 2, Seeding: 1, Downloaded: 30, Total: 150, Speed: 33, Upload: 6}) {
		t.Fatalf("initial snapshot: %+v", got)
	}
	c.progress(core.Delta{Sequence: 8, Removed: []string{"a"}}) // already in snapshot
	c.progress(core.Delta{Sequence: 9, Tasks: []task.Task{
		{ID: "a", Status: task.Downloading, Downloaded: 60, Total: -1, Speed: 42},
		{ID: "b", Status: task.Verifying, Downloaded: 40, Total: 50, Speed: 11},
	}})
	if got := read(); got != (FloatingSummary{Active: 2, Seeding: 1, Downloaded: 100, Total: -1, Speed: 42, Upload: 4}) {
		t.Fatalf("unknown length or stale speed: %+v", got)
	}
	c.progress(core.Delta{Sequence: 10, Removed: []string{"c", "a"}, Tasks: []task.Task{{ID: "b", Status: task.Completed}}})
	if got := read(); got != (FloatingSummary{}) || calls != 1 {
		t.Fatalf("idle summary: %+v, snapshot reads: %d", got, calls)
	}
}

func TestCompactMetersResync(t *testing.T) {
	var c compactState
	c.meters.read(func() core.Snapshot {
		// A concurrent update cannot block on List or be lost behind it.
		c.progress(core.Delta{Sequence: 2})
		return core.Snapshot{Sequence: 1}
	})
	snapshot := func() core.Snapshot {
		return core.Snapshot{Sequence: 2, Tasks: []task.Task{
			{ID: "1", Status: task.Downloading, Total: math.MaxInt64},
			{ID: "2", Status: task.Downloading, Total: math.MaxInt64},
		}}
	}
	if got := c.meters.read(snapshot); got.Active != 2 || got.Total <= 0 {
		t.Fatalf("stale bootstrap or wrapped total: %+v", got)
	}
	c.progress(core.Delta{Sequence: 4})
	if got := c.meters.read(func() core.Snapshot { return core.Snapshot{Sequence: 4} }); got.Active != 0 {
		t.Fatalf("missed delta was not resynchronized: %+v", got)
	}
}

// Exercise the scheduler and SQLite store, replacing only the external transfer.
type compactTestEngine struct{}

func (compactTestEngine) Name() string                      { return "compact-test" }
func (compactTestEngine) Capabilities() engine.Capabilities { return engine.Capabilities{} }
func (compactTestEngine) Prepare(_ context.Context, item task.Task) (engine.PreparedTask, error) {
	return engine.PreparedTask{Task: item}, nil
}
func (compactTestEngine) Run(ctx context.Context, _ engine.PreparedTask, report engine.Reporter) error {
	if err := report(engine.Progress{Status: task.Downloading, Total: 400, Downloaded: 100, Speed: 2048}); err != nil {
		return err
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestCompactScheduler(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	s := &TaskService{shell: &desktopShell{ctx: t.Context()}}
	s.shell.config.Store(&Settings{Locale: "en-US"})
	changes := make(chan task.Task, 8)
	s.manager, err = core.New(db, compactTestEngine{}, dir, func(d core.Delta) {
		s.compact.progress(d) // the only listener; no main-window progress events
		for _, item := range d.Tasks {
			if item.Status == task.Downloading || item.Status == task.Paused {
				changes <- item
			}
		}
	})
	if err != nil {
		db.Close()
		t.Fatal(err)
	}
	defer s.manager.Close()
	if got, err := s.FloatingStats(); err != nil || got != (FloatingSummary{Locale: "en-US"}) {
		t.Fatalf("initial: %+v, %v", got, err)
	}
	if err := s.manager.Create(task.Input{URL: "https://example.org/file", Name: "file"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []task.Status{task.Downloading, task.Paused} {
		select {
		case item := <-changes:
			if item.Status != want {
				t.Fatalf("unexpected transition: %v", item.Status)
			}
			got, err := s.FloatingStats()
			if err != nil {
				t.Fatal(err)
			}
			if want == task.Downloading {
				if got != (FloatingSummary{Locale: "en-US", Active: 1, Total: 400, Downloaded: 100, Speed: 2048}) {
					t.Fatalf("live sample: %+v", got)
				}
				s.shell.config.Store(&Settings{Locale: "zh-CN"})
				if err := s.Pause(item.ID); err != nil {
					t.Fatal(err)
				}
			} else if got != (FloatingSummary{Locale: "zh-CN"}) {
				t.Fatalf("paused: %+v", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing scheduler transition to %v", want)
		}
	}
}

func TestCompactPrefillValidation(t *testing.T) {
	var s TaskService
	if !errors.Is(s.OpenFloatingWindow(), errCompactUnavailable) || !errors.Is(s.ShowMainWindow(), errCompactUnavailable) {
		t.Fatal("unavailable shell should reject window operations")
	}
	if _, err := s.FloatingStats(); !errors.Is(err, errCompactUnavailable) {
		t.Fatalf("unexpected summary when unavailable: %v", err)
	}
	const link = "https://example.org/file?signature=private"
	for _, invalid := range []string{"", "file:///tmp/file", "downplus://add?url=" + link, "https://u:p@example.org/a", "javascript:alert(1)",
		link + "\nnot-a-url", strings.Repeat(link+"\n", 101), strings.Repeat("0", 40), "torrent://" + strings.Repeat("a", 40)} {
		err := s.PrefillFloatingLinks(invalid)
		if err == nil || errors.Is(err, errCompactUnavailable) || strings.Contains(err.Error(), "private") {
			t.Fatal("an invalid drop reached activation or was echoed in the error")
		}
	}
	// Valid text reaches main-window activation, never manager.Create (nil).
	if err := s.PrefillFloatingLinks(link + "\r\nhttps://example.org/second"); !errors.Is(err, errCompactUnavailable) {
		t.Fatalf("valid links rejected: %v", err)
	}
}
