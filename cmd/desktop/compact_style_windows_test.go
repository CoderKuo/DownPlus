package main

import (
	"runtime"
	"testing"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

func TestCompactSnapAxis(t *testing.T) {
	for _, test := range []struct{ position, size, start, end, threshold, want int }{
		{-1904, 336, -1920, 0, 16, -1920}, // left display
		{-1903, 336, -1920, 0, 16, -1903},
		{-340, 336, -1920, 0, 16, -336},
		{-180, 336, -1920, 0, 16, -336}, // keep panel in the work area
		{62, 156, 48, 1080, 16, 48},     // top taskbar
		{861, 156, 0, 1040, 24, 884},    // 150% DPI, bottom taskbar
		{510, 156, 0, 1040, 24, 510},
		{9, 336, 0, 346, 16, 10}, // choose the closer of two edges
		{100, 336, 10, 325, 16, 10},
	} {
		if got := snapAxis(test.position, test.size, test.start, test.end, test.threshold); got != test.want {
			t.Errorf("%+v: got %d", test, got)
		}
	}
}

func TestCompactNativeLayerAndSnap(t *testing.T) {
	// A hidden Win32 control tests the actual system attributes without
	// starting WebView2, changing focus or relying on pointer automation.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd := w32.CreateWindowEx(w32.WS_EX_TOOLWINDOW, class, nil, w32.WS_POPUP, 0, 0, 336, 156, 0, 0, 0, nil)
	if hwnd == 0 {
		t.Fatal("cannot create test window")
	}
	defer w32.DestroyWindow(hwnd)
	readAlpha := windows.NewLazySystemDLL("user32.dll").NewProc("GetLayeredWindowAttributes")
	previous := FloatingStyle{Opacity: 100}
	for _, next := range []FloatingStyle{{Opacity: 100, ClickThrough: true}, {Opacity: 60, ClickThrough: true}, {Opacity: 60}, {Opacity: 100}} {
		if !setFloatingLayer(hwnd, previous, next) {
			t.Fatalf("failed to apply %+v", next)
		}
		style := w32.GetWindowLong(hwnd, w32.GWL_EXSTYLE)
		if (style&w32.WS_EX_TRANSPARENT != 0) != next.ClickThrough || style&w32.WS_EX_TOOLWINDOW == 0 {
			t.Fatalf("incorrect native mouse or taskbar state: %x", style)
		}
		var alpha byte
		if ok, _, _ := readAlpha.Call(uintptr(hwnd), 0, uintptr(unsafe.Pointer(&alpha)), 0); ok == 0 || int(alpha) != next.Opacity*255/100 {
			t.Fatalf("unexpected native opacity: %d", alpha)
		}
		previous = next
	}
	work := w32.GetMonitorInfoForWindow(hwnd).RcWork
	if !w32.SetWindowPos(hwnd, 0, int(work.Left)+5, int(work.Top)+7, 0, 0, w32.SWP_NOZORDER|w32.SWP_NOACTIVATE|w32.SWP_NOSIZE) || !snapFloatingWindow(hwnd) {
		t.Fatal("could not snap to the work area")
	}
	if r := w32.GetWindowRect(hwnd); r.Left != work.Left || r.Top != work.Top {
		t.Fatal("did not snap to the work area", r, work)
	}
}
