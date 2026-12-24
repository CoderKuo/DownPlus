package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/w32"
)

func applyFloatingStyle(panel *application.WebviewWindow, previous, next FloatingStyle) bool {
	return setFloatingLayer(w32.HWND(uintptr(panel.NativeWindow())), previous, next)
}

// Use a single HWND layer for real desktop opacity and hit testing. Preserve
// unrelated extended styles (notably pin and taskbar state). Clearing mouse
// transparency on recovery must not depend on reapplying the alpha value.
func setFloatingLayer(hwnd w32.HWND, previous, next FloatingStyle) bool {
	if hwnd == 0 {
		return false
	}
	old := w32.GetWindowLong(hwnd, w32.GWL_EXSTYLE)
	style := old&^w32.WS_EX_TRANSPARENT | w32.WS_EX_LAYERED
	if next.ClickThrough {
		style |= w32.WS_EX_TRANSPARENT
	}
	if style != old {
		w32.SetWindowLong(hwnd, w32.GWL_EXSTYLE, uint32(style))
		if w32.GetWindowLong(hwnd, w32.GWL_EXSTYLE) != style {
			w32.SetWindowLong(hwnd, w32.GWL_EXSTYLE, uint32(old))
			return false
		}
	}
	if old&w32.WS_EX_LAYERED == 0 || previous.Opacity != next.Opacity {
		if !w32.SetLayeredWindowAttributes(hwnd, 0, byte((next.Opacity*255+50)/100), w32.LWA_ALPHA) {
			w32.SetWindowLong(hwnd, w32.GWL_EXSTYLE, uint32(old))
			return false
		}
	}
	return true
}

func snapAxis(pos, size, start, end, distance int) int {
	last := end - size
	if last <= start {
		return start
	}
	if pos-start <= distance && pos-start <= last-pos {
		return start
	}
	if last-pos <= distance {
		return last
	}
	return pos
}

func snapFloatingWindow(hwnd w32.HWND) bool {
	// Use physical coordinates throughout, including for displays above or
	// left of the primary monitor. RcWork excludes docked taskbars.
	work := w32.GetMonitorInfoForWindow(hwnd).RcWork
	r := w32.GetWindowRect(hwnd)
	if work.Right <= work.Left || work.Bottom <= work.Top || r.Right <= r.Left || r.Bottom <= r.Top {
		return false
	}
	distance := 16
	if w32.HasGetDpiForWindowFunc() {
		distance = max(distance, distance*int(w32.GetDpiForWindow(hwnd))/96)
	}
	x := snapAxis(int(r.Left), int(r.Right-r.Left), int(work.Left), int(work.Right), distance)
	y := snapAxis(int(r.Top), int(r.Bottom-r.Top), int(work.Top), int(work.Bottom), distance)
	return (x == int(r.Left) && y == int(r.Top)) || w32.SetWindowPos(hwnd, 0, x, y, 0, 0,
		w32.SWP_NOSIZE|w32.SWP_NOZORDER|w32.SWP_NOACTIVATE)
}

func (c *compactState) watchMovement(panel *application.WebviewWindow) {
	// Wails maps WM_EXITSIZEMOVE to either event depending on whether
	// the button has already been released. Never fight an ongoing drag.
	onEnd := func(*application.WindowEvent) {
		application.InvokeAsync(func() {
			if c.closing.Load() || c.panel.Load() != panel || panel.IsMinimised() {
				return
			}
			v := *c.style.Load()
			if v.Snap && !snapFloatingWindow(w32.HWND(uintptr(panel.NativeWindow()))) {
				v.Snap, v.CanSnap = false, false
				v.Revision++
				c.style.Store(&v)
			}
		})
	}
	panel.OnWindowEvent(events.Windows.WindowEndMove, onEnd)
	panel.OnWindowEvent(events.Windows.WindowEndResize, onEnd)
	// Wails resets the layered alpha to 255 during a per-monitor DPI resize.
	panel.OnWindowEvent(events.Windows.WindowDPIChanged, func(*application.WindowEvent) {
		application.InvokeAsync(func() {
			if c.closing.Load() || c.panel.Load() != panel {
				return
			}
			v := *c.style.Load()
			if v.Opacity < 100 && !applyFloatingStyle(panel, FloatingStyle{Opacity: 100}, v) {
				v.Opacity, v.CanOpacity = 100, false
				v.Revision++
				c.style.Store(&v)
			}
		})
	})
}
