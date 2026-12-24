package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func trayAvailable(context.Context) bool { return true }

func openResult(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("open")
	return windows.ShellExecute(0, verb, name, nil, nil, windows.SW_SHOWNORMAL)
}

// Avoid installing a COM activation server for simple one-way notifications.
// This transient icon belongs to our main HWND, not the Wails tray window.
type notificationCenter struct {
	mu    sync.Mutex
	icon  w32.NOTIFYICONDATA
	timer *time.Timer
}

func (n *notificationCenter) send(sh *desktopShell, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if sh.ctx.Err() != nil {
		return sh.ctx.Err()
	}
	icon := w32.LoadIconWithResourceID(w32.GetModuleHandle(""), 3)
	if icon == 0 {
		icon = w32.LoadIconWithResourceID(0, w32.IDI_INFORMATION)
	}
	nid := w32.NOTIFYICONDATA{HWnd: uintptr(sh.win.NativeWindow()), UID: 1,
		UFlags:      w32.NIF_INFO | w32.NIF_ICON | w32.NIF_TIP,
		HIcon:       icon,
		DwInfoFlags: w32.NIIF_INFO | w32.NIIF_RESPECT_QUIET_TIME,
	}
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	copy(nid.SzTip[:], utf16.Encode([]rune("DownPlus")))
	copy(nid.SzInfoTitle[:], nid.SzTip[:])
	copy(nid.SzInfo[:], utf16.Encode([]rune(body)))
	if nid.HWnd == 0 || !(w32.ShellNotifyIcon(w32.NIM_MODIFY, &nid) || w32.ShellNotifyIcon(w32.NIM_ADD, &nid)) {
		return errors.New("系统通知不可用")
	}
	n.icon = nid
	if n.timer != nil {
		n.timer.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(20*time.Second, func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if n.timer == timer {
			n.remove()
		}
	})
	n.timer = timer
	return nil
}

func (n *notificationCenter) remove() {
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
		w32.ShellNotifyIcon(w32.NIM_DELETE, &n.icon)
	}
}

func (n *notificationCenter) close() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.remove()
}

const (
	classes      = `Software\Classes\`
	capabilities = `Software\DownPlus\Capabilities`
	runKey       = `Software\Microsoft\Windows\CurrentVersion\Run`
	commandKey   = `\shell\open\command`
)

type registryEntry struct{ path, name, value string }

func (e registryEntry) change(enable bool) (bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, e.path, registry.QUERY_VALUE|registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		if !enable {
			return false, nil
		}
		k, _, err = registry.CreateKey(registry.CURRENT_USER, e.path, registry.QUERY_VALUE|registry.SET_VALUE)
	}
	if err != nil {
		return false, err
	}
	defer k.Close()
	value, kind, err := k.GetStringValue(e.name)
	if errors.Is(err, registry.ErrNotExist) {
		if !enable {
			return false, nil
		}
		return true, k.SetStringValue(e.name, e.value)
	}
	if err != nil {
		return false, err
	}
	if value != e.value || kind != registry.SZ {
		if enable {
			return false, errors.New("已有其他程序注册该入口，未覆盖")
		}
		return false, nil
	}
	if enable {
		return false, nil
	}
	return true, k.DeleteValue(e.name)
}

func applyRegistry(entries []registryEntry, enable bool) (undoChanges, error) {
	var undo undoChanges
	for _, e := range entries {
		changed, err := e.change(enable)
		if err != nil {
			return undo, err
		}
		if changed {
			undo = append(undo, func() error {
				_, err := e.change(!enable)
				return err
			})
		}
	}
	return undo, nil
}

func quotedExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil || !filepath.IsAbs(exe) || strings.ContainsAny(exe, "\"%\r\n") {
		return "", errors.New("程序路径无法用于系统集成")
	}
	return `"` + exe + `"`, nil
}

func setAutoStart(enable bool) (undoChanges, error) {
	exe, err := quotedExecutable()
	if err != nil {
		return nil, err
	}
	return applyRegistry([]registryEntry{{runKey, "DownPlus", exe}}, enable)
}

// Advertise existing types as alternatives in Default Apps. Do not write to
// UserChoice or change an existing magnet/torrent default. The private URL
// scheme points at one quoted argument, never a command interpreter.
func associationValues(exe string) []registryEntry {
	cmd := exe + ` "%1"`
	return []registryEntry{
		{classes + `downplus` + commandKey, "", cmd},
		{classes + `downplus`, "", "URL:DownPlus"},
		{classes + `downplus`, "URL Protocol", ""},
		{classes + `DownPlus.Magnet` + commandKey, "", cmd},
		{classes + `DownPlus.Magnet`, "", "URL:Magnet"},
		{classes + `DownPlus.Magnet`, "URL Protocol", ""},
		{classes + `DownPlus.Torrent` + commandKey, "", cmd},
		{classes + `DownPlus.Torrent`, "", "BitTorrent"},
		{classes + `.torrent\OpenWithProgids`, "DownPlus.Torrent", ""},
		{capabilities, "ApplicationName", "DownPlus"},
		{capabilities, "ApplicationDescription", "DownPlus Download Manager"},
		{capabilities + `\FileAssociations`, ".torrent", "DownPlus.Torrent"},
		{capabilities + `\URLAssociations`, "magnet", "DownPlus.Magnet"},
		{capabilities + `\URLAssociations`, "downplus", "downplus"},
		{`Software\RegisteredApplications`, "DownPlus", capabilities},
	}
}

func setAssociations(enable bool) (undoChanges, error) {
	exe, err := quotedExecutable()
	if err != nil {
		return nil, err
	}
	entries := associationValues(exe)
	for _, id := range []string{"downplus", "DownPlus.Magnet", "DownPlus.Torrent"} {
		k, err := registry.OpenKey(registry.CLASSES_ROOT, id+commandKey, registry.QUERY_VALUE)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		value, _, err := k.GetStringValue("")
		k.Close()
		if err != nil && !errors.Is(err, registry.ErrNotExist) || err == nil && value != exe+` "%1"` {
			return nil, errors.New("已有关联指向其他程序，未更改")
		}
	}
	undo, err := applyRegistry(entries, enable)
	if err == nil {
		// SHCNE_ASSOCCHANGED, SHCNF_IDLIST; no filesystem item supplied.
		windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify").Call(0x08000000, 0, 0, 0)
	}
	return undo, err
}
