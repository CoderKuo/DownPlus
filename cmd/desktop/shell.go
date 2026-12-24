package main

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"downplus/internal/core"
	"downplus/internal/task"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

//go:embed icons/downplus.png
var appIcon []byte

//go:embed icons/tray-template.png
var trayTemplate []byte

//go:embed icons/tray.png
var trayPNG []byte

//go:embed icons/DownPlus.ico
var trayICO []byte

type desktopShell struct {
	app                     *application.App
	win                     *application.WebviewWindow
	manager                 shellScheduler
	importTorrent           func(string) (string, error)
	maker                   *torrentMakerState
	ctx                     context.Context
	cancel                  context.CancelFunc
	path                    string
	config                  atomic.Pointer[Settings]
	saveMu                  sync.Mutex
	filesMu                 sync.Mutex
	autoStart, associations switchSetting

	onceReady sync.Once
	ready     chan struct{}
	changed   chan struct{}
	input     chan desktopInput
	notices   chan int
	completed map[string]bool // only accessed by the core delta stream
	resident  atomic.Bool
	tray      *application.SystemTray // UI thread only
	trayMenu  *application.Menu
}

func newShell(app *application.App, win *application.WebviewWindow, dir string, m *core.Manager, portable bool) (*desktopShell, error) {
	ctx, cancel := context.WithCancel(app.Context())
	sh := &desktopShell{
		app: app, win: win, manager: m, ctx: ctx, cancel: cancel,
		path:      filepath.Join(dir, "settings.json"),
		autoStart: setAutoStart, associations: setAssociations,
		ready: make(chan struct{}), changed: make(chan struct{}, 1),
		input: make(chan desktopInput, 16), notices: make(chan int, 32),
		completed: make(map[string]bool),
	}
	snap := m.List()
	defaults := Settings{Directory: snap.Directory, Concurrency: min(snap.Concurrency, 16), Locale: "zh-CN"}
	v, err := loadShellSettings(sh.path, defaults)
	if err != nil {
		// A damaged file should not hide the task database or turn on a
		// partially decoded system integration. Only an explicit save rewrites it.
		slog.Warn("桌面配置无效，本次采用安全默认值")
	}
	v.Portable = portable
	if portable {
		v.AutoStart = false
		v.Associations = false
	}
	sh.config.Store(&v)
	for _, t := range snap.Tasks {
		if downloaded(t) {
			sh.completed[t.ID] = true
		}
	}
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if sh.ctx.Err() == nil && sh.current().Tray && sh.resident.Load() && trayAvailable(sh.ctx) {
			e.Cancel()
			sh.onUI(func() {
				if sh.current().Tray && sh.resident.Load() {
					sh.win.Hide()
				}
			})
		}
	})
	win.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		sh.drop(e.Context().DroppedFiles())
	})
	// macOS delivers open events separately from argv. On Windows and Linux
	// Wails derives these same events from argv; do not import those twice.
	if runtime.GOOS == "darwin" {
		app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) {
			sh.launch([]string{e.Context().URL()}, true)
		})
		app.Event.OnApplicationEvent(events.Common.ApplicationOpenedWithFile, func(e *application.ApplicationEvent) {
			sh.launch([]string{e.Context().Filename()}, true)
		})
	}
	sh.launch(launchArguments(os.Args[1:], portable), false)
	go sh.run()
	return sh, nil
}

func (sh *desktopShell) Close() {
	sh.cancel()
	// OnShutdown runs on the UI thread. Wait only for non-UI writes/imports,
	// never for a pending clipboard read, a modal or a UI callback.
	sh.saveMu.Lock()
	sh.saveMu.Unlock()
	sh.filesMu.Lock()
	sh.filesMu.Unlock()
}

func (sh *desktopShell) onUI(fn func()) {
	if sh.ctx.Err() == nil {
		application.InvokeAsync(func() {
			if sh.ctx.Err() == nil {
				fn()
			}
		})
	}
}

func (sh *desktopShell) show() {
	sh.win.Show()
	if sh.win.IsMinimised() {
		sh.win.UnMinimise()
	}
	sh.win.Focus()
}

func (sh *desktopShell) updateTray(v Settings, enable bool) {
	if sh.tray != nil && !enable {
		sh.resident.Store(false)
		sh.tray.Destroy()
		sh.trayMenu.Destroy()
		sh.tray, sh.trayMenu = nil, nil
		if !sh.win.IsVisible() {
			sh.show()
		}
	}
	if !enable {
		return
	}
	if sh.tray == nil {
		tray := sh.app.SystemTray.New()
		if runtime.GOOS == "darwin" {
			tray.SetTemplateIcon(trayTemplate)
		} else {
			// Wails selects the ICO frame matching the Windows tray's DPI.
			if runtime.GOOS == "windows" {
				tray.SetIcon(trayICO)
			} else {
				tray.SetIcon(trayPNG)
			}
			tray.OnClick(func() { sh.onUI(sh.show) })
			if runtime.GOOS == "linux" {
				tray.SetLabel("DownPlus")
			}
		}
		tray.SetTooltip("DownPlus")
		sh.tray = tray
	}
	menu := sh.app.Menu.New()
	menu.Add(v.text("显示 DownPlus", "Show DownPlus")).OnClick(func(*application.Context) { sh.onUI(sh.show) })
	menu.Add(v.text("隐藏到托盘", "Hide to tray")).OnClick(func(*application.Context) {
		sh.onUI(func() {
			if sh.resident.Load() {
				sh.win.Hide()
			}
		})
	})
	menu.AddSeparator()
	menu.Add(v.text("退出", "Quit")).OnClick(func(*application.Context) {
		sh.resident.Store(false)
		sh.app.Quit()
	})
	sh.tray.SetMenu(menu)
	if sh.trayMenu != nil {
		sh.trayMenu.Destroy()
	}
	sh.trayMenu = menu
	sh.resident.Store(true)
}

func downloaded(t task.Task) bool { return t.Status == task.Completed || t.Status == task.Seeding }

// Called from core's single event goroutine, never wait for the UI or OS.
func (sh *desktopShell) Progress(delta core.Delta) {
	if sh.ctx.Err() != nil {
		return
	}
	for _, id := range delta.Removed {
		delete(sh.completed, id)
	}
	n := 0
	for _, t := range delta.Tasks {
		if !downloaded(t) {
			delete(sh.completed, t.ID)
			continue
		}
		if !sh.completed[t.ID] && !t.Trashed {
			n++
		}
		sh.completed[t.ID] = true
	}
	if n > 0 && sh.current().Notifications {
		select {
		case sh.notices <- n:
		default:
		}
	}
}

func (sh *desktopShell) run() {
	select {
	case <-sh.ctx.Done():
		return
	case <-sh.ready:
	}
	// OS permission prompts can block, especially on first use on macOS.
	// Keep them off the input and settings loop as well as the core stream.
	go sh.runNotifications()
	var clipboard *clipboardState
	var tick <-chan time.Time
	var ticker *time.Ticker
	defer func() {
		if ticker != nil {
			ticker.Stop()
		}
	}()
	var previous Settings
	syncSettings := func() {
		v := sh.current()
		if previous.Tray != v.Tray || (v.Tray && previous.Locale != v.Locale) {
			enable := v.Tray && trayAvailable(sh.ctx)
			sh.onUI(func() { sh.updateTray(v, enable) })
		}
		if previous.Notifications && !v.Notifications {
			select {
			case sh.notices <- 0:
			default:
			}
		}
		if previous.Clipboard != v.Clipboard {
			if v.Clipboard {
				clipboard = &clipboardState{}
				ticker = time.NewTicker(time.Second)
				tick = ticker.C
				sh.pollClipboard(clipboard)
			} else {
				ticker.Stop()
				ticker, tick, clipboard = nil, nil, nil
			}
		}
		previous = v
	}
	syncSettings()
	for sh.ctx.Err() == nil {
		select {
		case <-sh.ctx.Done():
			return
		case <-sh.changed:
			syncSettings()
		case in := <-sh.input:
			sh.handle(in)
		case <-tick:
			sh.pollClipboard(clipboard)
		}
	}
}

func (sh *desktopShell) runNotifications() {
	var notify notificationCenter
	defer notify.close()
	for sh.ctx.Err() == nil {
		select {
		case <-sh.ctx.Done():
			return
		case n := <-sh.notices:
			v := sh.current()
			if !v.Notifications || n == 0 {
				notify.close()
				continue
			}
			body := v.text("下载完成", "Download complete")
			if n == workflowFailureNotice {
				body = v.text("下载工作流已停止，请查看执行记录", "Download workflow stopped. Check the run history.")
			} else if n > 1 {
				body = fmt.Sprintf(v.text("%d 个任务下载完成", "%d downloads complete"), n)
			}
			if err := notify.send(sh, body); err != nil && sh.ctx.Err() == nil {
				slog.Warn("无法发送系统通知，请检查通知权限")
			}
		}
	}
}

func (sh *desktopShell) pollClipboard(c *clipboardState) {
	if !c.pending.CompareAndSwap(false, true) {
		return
	}
	sh.onUI(func() {
		defer c.pending.Store(false)
		if text := c.poll(sh.current().Clipboard, sh.app.Clipboard.Text); text != "" && sh.current().Clipboard && sh.ctx.Err() == nil {
			// Copying our own magnet is a share action, not a request to
			// download it. Explicit imports and external activations still work.
			if sh.maker != nil && sh.maker.ownsMagnet(text) {
				return
			}
			sh.app.Event.Emit("desktop:input", text)
		}
	})
}
