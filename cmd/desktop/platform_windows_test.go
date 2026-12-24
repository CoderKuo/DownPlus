package main

import (
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/w32"
)

func TestDesktopWindowsIcons(t *testing.T) {
	if w32.LoadIconWithResourceID(w32.GetModuleHandle(""), 3) == 0 {
		t.Fatal("missing Wails window icon resource")
	}
	icon, err := w32.CreateSmallHIconFromImage(trayICO)
	if err != nil || icon == 0 {
		t.Fatal("cannot load Windows tray icon", err)
	}
	w32.DestroyIcon(icon)
}

func TestDesktopShellRejectAmbiguousWindowsPaths(t *testing.T) {
	for _, path := range []string{`C:\.. \test.torrent`, `C:\data.\test.torrent`, `C:\a.txt:ads.torrent`, `C:\nul.torrent`, `\\?\C:\test.torrent`, `\\.\pipe\test.torrent`} {
		if importPath(path, true) {
			t.Fatal("unexpected Windows path", path)
		}
	}
}

func TestDesktopShellAssociationValues(t *testing.T) {
	const exe = `"C:\Program Files\DownPlus\DownPlus.exe"`
	commands := 0
	for _, e := range associationValues(exe) {
		if strings.Contains(e.path, `UserChoice`) || e.path == classes+`magnet` || (e.path == classes+`.torrent` && e.name == "") {
			t.Fatal("changed existing defaults", e)
		}
		if strings.HasSuffix(e.path, commandKey) {
			commands++
			if e.value != exe+` "%1"` {
				t.Fatal("unquoted association command", e)
			}
		}
	}
	if commands != 3 {
		t.Fatalf("got %d programs", commands)
	}
}
