package main

import (
	"errors"
	"runtime"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Immutable snapshots are published by the UI thread and read by FloatingStats.
// The revision spans panel lifetimes: a delayed WebView call cannot make a new
// or just-recovered window transparent to clicks again.
type FloatingStyle struct {
	Revision        uint `json:"revision"`
	Opacity         int  `json:"opacity"`
	Snap            bool `json:"snap"`
	ClickThrough    bool `json:"clickThrough"`
	CanOpacity      bool `json:"canOpacity"`
	CanSnap         bool `json:"canSnap"`
	CanClickThrough bool `json:"canClickThrough"`
}

var errFloatingStyle = errors.New("无法应用悬浮窗设置")

func (c *compactState) initStyle(panel *application.WebviewWindow) {
	win := runtime.GOOS == "windows"
	style := FloatingStyle{Revision: 1, Opacity: 100, Snap: win, CanOpacity: win,
		CanSnap: win, CanClickThrough: win || runtime.GOOS == "darwin"}
	if previous := c.style.Load(); previous != nil {
		style.Revision = previous.Revision + 1
	}
	c.style.Store(&style)
	c.watchMovement(panel)
}

func (s *TaskService) SetFloatingStyle(revision uint, opacity int, snap, clickThrough bool) (FloatingStyle, error) {
	if s.app == nil || s.shell == nil || s.shell.ctx.Err() != nil || s.compact.closing.Load() {
		return FloatingStyle{}, errCompactUnavailable
	}
	return application.InvokeSyncWithResultAndError(func() (FloatingStyle, error) {
		if s.shell.ctx.Err() != nil {
			return FloatingStyle{}, errCompactUnavailable
		}
		return s.compact.setStyle(revision, opacity, snap, clickThrough)
	})
}

func (c *compactState) setStyle(revision uint, opacity int, snap, clickThrough bool) (FloatingStyle, error) {
	panel, current := c.panel.Load(), c.style.Load()
	if c.closing.Load() || panel == nil || current == nil || revision != current.Revision {
		return FloatingStyle{}, errCompactUnavailable
	}
	// Don't trust capability flags from a WebView or allow an invisible panel.
	if opacity < 40 || opacity > 100 || (!current.CanOpacity && opacity != 100) ||
		(snap && !current.CanSnap) || (clickThrough && !current.CanClickThrough) {
		return FloatingStyle{}, errFloatingStyle
	}
	next := *current
	next.Revision++
	next.Opacity, next.Snap, next.ClickThrough = opacity, snap, clickThrough
	if opacity != current.Opacity || clickThrough != current.ClickThrough {
		if !applyFloatingStyle(panel, *current, next) {
			return FloatingStyle{}, errFloatingStyle
		}
	}
	c.style.Store(&next)
	return next, nil
}
