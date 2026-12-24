package main

import (
	"errors"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func TestCompactStyleLifecycle(t *testing.T) {
	var s TaskService
	if _, err := s.SetFloatingStyle(0, 100, false, true); !errors.Is(err, errCompactUnavailable) {
		t.Fatal("must not create a hidden panel on a settings call")
	}
	c := &s.compact
	create := func() *application.WebviewWindow { return application.NewWindow(application.WebviewWindowOptions{}) }
	main := create()
	panel, err := c.open(main, create)
	if err != nil {
		t.Fatal(err)
	}
	initial := c.style.Load()
	if initial.Opacity != 100 || initial.ClickThrough || initial.Snap != initial.CanSnap {
		t.Fatal("unsafe initial settings", initial)
	}
	for _, n := range []int{-1, 0, 39, 101} {
		if _, err := c.setStyle(initial.Revision, n, false, false); !errors.Is(err, errFloatingStyle) {
			t.Fatal("invalid opacity accepted", n)
		}
	}
	if _, err := c.setStyle(initial.Revision, 100, false, true); !errors.Is(err, errFloatingStyle) || c.style.Load() != initial {
		t.Fatal("an uncreated native window cannot report click-through success")
	}
	next, err := c.setStyle(initial.Revision, 100, false, false)
	if err != nil || next.Revision <= initial.Revision || next.Snap {
		t.Fatal("settings update", next, err)
	}
	if reopened, err := c.open(main, create); err != nil || reopened != panel || c.style.Load().Snap || c.style.Load().ClickThrough {
		t.Fatal("recovery must reuse the window and preserve safe preferences")
	}
	if _, err := c.setStyle(next.Revision, 100, false, true); !errors.Is(err, errCompactUnavailable) {
		t.Fatal("a stale click-through request raced main window recovery")
	}
	old := c.style.Load()
	panel.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) { e.Cancel() })
	panel.HandleWindowEvent(uint(events.Common.WindowClosing))
	if _, err := c.setStyle(old.Revision, 100, false, false); !errors.Is(err, errCompactUnavailable) {
		t.Fatal("closed panel accepted updates")
	}
	if _, err := c.open(main, create); err != nil || c.style.Load().Revision <= old.Revision || c.style.Load().ClickThrough {
		t.Fatal("panel lifetime must invalidate old commands", err)
	}
}

func TestCompactUnsupportedStyle(t *testing.T) {
	var c compactState
	c.panel.Store(application.NewWindow(application.WebviewWindowOptions{}))
	disabled := &FloatingStyle{Revision: 7, Opacity: 100}
	c.style.Store(disabled)
	for _, attempt := range []FloatingStyle{{Opacity: 95}, {Opacity: 100, Snap: true}, {Opacity: 100, ClickThrough: true}} {
		if _, err := c.setStyle(7, attempt.Opacity, attempt.Snap, attempt.ClickThrough); !errors.Is(err, errFloatingStyle) || c.style.Load() != disabled {
			t.Fatalf("unsupported settings changed state: %+v", attempt)
		}
	}
}
