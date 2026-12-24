//go:build !windows

package main

import "github.com/wailsapp/wails/v3/pkg/application"

// The macOS backend exposes native click-through. Don't pretend that changing
// a DOM element's opacity or pointer-events changes the OS window on GTK.
func applyFloatingStyle(panel *application.WebviewWindow, _, next FloatingStyle) bool {
	if !next.CanClickThrough || panel.NativeWindow() == nil {
		return false
	}
	panel.SetIgnoreMouseEvents(next.ClickThrough)
	return panel.IsIgnoreMouseEvents() == next.ClickThrough
}

func (*compactState) watchMovement(*application.WebviewWindow) {}
