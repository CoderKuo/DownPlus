package main

import (
	"errors"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

type compactState struct {
	panel   atomic.Pointer[application.WebviewWindow]
	style   atomic.Pointer[FloatingStyle]
	closing atomic.Bool
	bind    sync.Once
	meters  compactMeters
}

func floatingOptions(v Settings, screen *application.Screen) application.WebviewWindowOptions {
	opt := application.WebviewWindowOptions{
		Name: "downplus-floating", Title: v.text("Down+ 悬浮窗", "Down+ floating window"), URL: "/?window=floating",
		Width: 336, Height: 156, Frameless: true, DisableResize: true, AlwaysOnTop: true,
		MinimiseButtonState: application.ButtonDisabled, MaximiseButtonState: application.ButtonDisabled,
		FullscreenButtonState: application.ButtonDisabled, DefaultContextMenuDisabled: true,
		Windows: application.WindowsWindow{HiddenOnTaskbar: true},
	}
	// Keep the pinned panel away from the main window's centered dialogs.
	// Wails interprets X and Y relative to the supplied display's work area.
	if screen != nil && screen.WorkArea.Width >= opt.Width+32 && screen.WorkArea.Height >= opt.Height+80 {
		opt.Screen, opt.InitialPosition = screen, application.WindowXY
		opt.X, opt.Y = screen.WorkArea.Width-opt.Width-16, 64
	}
	return opt
}

var errCompactUnavailable = errors.New("桌面服务尚未就绪")

// Serialize creation and activation on the native UI thread, never on the
// scheduler's event goroutine. A second click reuses even an unpinned panel.
func (s *TaskService) OpenFloatingWindow() error {
	if s.app == nil || s.window == nil || s.shell == nil || s.shell.ctx.Err() != nil {
		return errCompactUnavailable
	}
	return application.InvokeSyncWithError(func() error {
		if s.shell.ctx.Err() != nil {
			return errCompactUnavailable
		}
		panel, err := s.compact.open(s.window, func() *application.WebviewWindow {
			screen, _ := s.window.GetScreen()
			return s.app.Window.NewWithOptions(floatingOptions(s.shell.current(), screen))
		})
		if err != nil {
			return err
		}
		if !panel.IsVisible() {
			panel.Show()
		}
		if panel.IsMinimised() {
			panel.UnMinimise()
		}
		panel.Focus()
		return nil
	})
}

func (c *compactState) open(main *application.WebviewWindow, create func() *application.WebviewWindow) (*application.WebviewWindow, error) {
	c.bind.Do(func() {
		// The shell's earlier tray hook cancels WindowClosing before this
		// hook. Only an actual main-window close should take the panel down.
		main.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
			c.closing.Store(true)
			if panel := c.panel.Load(); panel != nil {
				panel.Close()
			}
		})
	})
	if c.closing.Load() {
		return nil, errCompactUnavailable
	}
	if panel := c.panel.Load(); panel != nil {
		// The main title-bar button is always an escape hatch, even when
		// the panel itself no longer receives pointer or drag events.
		v := c.style.Load()
		if _, err := c.setStyle(v.Revision, v.Opacity, v.Snap, false); err != nil {
			panel.Close() // don't leave an unrecoverable overlay on screen
			return nil, err
		}
		return panel, nil
	}
	panel := create()
	c.initStyle(panel)
	c.panel.Store(panel)
	panel.RegisterHook(events.Common.WindowClosing, func(*application.WindowEvent) {
		// Let Wails destroy the WebView, including its timer. A late close
		// from the old window must not clear the next window's pointer.
		c.panel.CompareAndSwap(panel, nil)
	})
	if c.closing.Load() {
		panel.Close()
		return nil, errCompactUnavailable
	}
	return panel, nil
}

func (s *TaskService) ShowMainWindow() error { return s.activateMain("") }

func (s *TaskService) PrefillFloatingLinks(text string) error {
	links := linkList(text, false)
	if links == "" || len(links) > maxInput {
		return errors.New("请拖入有效的下载链接")
	}
	return s.activateMain(links)
}

func (s *TaskService) activateMain(links string) error {
	if s.shell == nil || s.window == nil || s.shell.ctx.Err() != nil || s.compact.closing.Load() {
		return errCompactUnavailable
	}
	return application.InvokeSyncWithError(func() error {
		if s.shell.ctx.Err() != nil || s.compact.closing.Load() {
			return errCompactUnavailable
		}
		s.shell.show()
		if links != "" {
			// EmitEvent broadcasts to every WebView. Target only the main
			// window's existing draft-aware, confirmation-only input queue.
			s.window.DispatchWailsEvent(&application.CustomEvent{Name: "desktop:input", Data: links})
		}
		return nil
	})
}
