package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"downplus/internal/update"
	"github.com/godbus/dbus/v5"
)

func trayAvailable(parent context.Context) bool {
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	conn, err := dbus.SessionBus()
	if err != nil {
		return false
	}
	var active bool
	return conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, "org.kde.StatusNotifierWatcher").Store(&active) == nil && active
}

type notificationCenter struct{}

func (*notificationCenter) close() {}
func (*notificationCenter) send(sh *desktopShell, body string) error {
	ctx, cancel := context.WithTimeout(sh.ctx, 3*time.Second)
	defer cancel()
	conn, err := dbus.SessionBus()
	if err != nil {
		return err
	}
	const bus = "org.freedesktop.Notifications"
	icon, _ := desktopProfile(update.Version)
	return conn.Object(bus, "/org/freedesktop/Notifications").CallWithContext(ctx, bus+".Notify", 0,
		"DownPlus", uint32(0), icon, "DownPlus", body, []string{}, map[string]dbus.Variant{}, int32(-1)).Err
}

func desktopEntry(exe string, associations bool) ([]byte, error) {
	if !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\\\"`$%") || strings.IndexFunc(exe, unicode.IsControl) >= 0 {
		return nil, errors.New("程序路径无法用于桌面入口")
	}
	entry := "[Desktop Entry]\nType=Application\nName=DownPlus\nTerminal=false\nExec=\"" + exe + "\""
	if associations {
		entry += " %u\nNoDisplay=true\nMimeType=x-scheme-handler/downplus;x-scheme-handler/magnet;application/x-bittorrent;"
	}
	return []byte(entry + "\n"), nil
}

func setAutoStart(enable bool) (undoChanges, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	entry, err := desktopEntry(exe, false)
	if err != nil {
		return nil, err
	}
	return switchOwnedFile(filepath.Join(dir, "autostart", "downplus.desktop"), entry, enable)
}

func refreshAssociations(dir string) error {
	tool, err := exec.LookPath("update-desktop-database")
	if errors.Is(err, exec.ErrNotFound) {
		return nil // Desktops without desktop-file-utils rescan at login.
	}
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tool, dir).Run()
}

func setAssociations(enable bool) (undoChanges, error) {
	dir := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(home, ".local", "share")
	}
	dir = filepath.Join(dir, "applications")
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	entry, err := desktopEntry(exe, true)
	if err != nil {
		return nil, err
	}
	undo, err := switchOwnedFile(filepath.Join(dir, "downplus-handler.desktop"), entry, enable)
	if err != nil || len(undo) == 0 {
		return undo, err
	}
	return undoChanges{func() error { return errors.Join(undo.rollback(), refreshAssociations(dir)) }}, refreshAssociations(dir)
}
