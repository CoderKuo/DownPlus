package main

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"downplus/frontend"
	"downplus/internal/core"
	"downplus/internal/desktopapp"
	"downplus/internal/plugins"
	"downplus/internal/update"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

func main() {
	// Worker processes must never acquire the desktop singleton or open a task DB.
	if plugins.RunWorker() {
		return
	}
	if err := run(); err != nil {
		slog.Error("DownPlus 启动失败", "error", err)
		os.Exit(1)
	}
}

// Development builds must not adopt another release's database, task history,
// browser profile or singleton. Keep each channel stable across its upgrades.
func desktopProfile(version string) (folder, instance string) {
	if strings.Contains(version, "-dev") {
		return "DownPlusDev", "com.downplus.desktop.dev"
	}
	return "DownPlus", "com.downplus.desktop"
}
func run() error {
	assets, err := fs.Sub(frontend.Assets, "dist")
	if err != nil {
		return err
	}
	if _, err = fs.Stat(assets, "index.html"); err != nil {
		return errors.New("请先运行 pnpm --dir frontend build")
	}
	profile, err := chooseProfile(update.Version, os.Args[1:])
	if err != nil {
		return err
	}
	dir, instance := profile.dir, profile.instance
	var current atomic.Pointer[desktopShell]
	// Never invoke a synchronous WebView operation on the scheduler's event goroutine:
	// shutdown can be waiting for it on the UI thread.
	var visible atomic.Bool
	visible.Store(true)
	svc := &TaskService{}
	app := application.New(application.Options{
		Name: "DownPlus", Description: "Down+ 下载管理器", Icon: appIcon, LogLevel: slog.LevelWarn,
		Services: []application.Service{application.NewService(svc)},
		Windows:  application.WindowsOptions{WebviewUserDataPath: filepath.Join(dir, "cache", "WebView2")},
		SingleInstance: &application.SingleInstanceOptions{UniqueID: instance, OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
			if sh := current.Load(); sh != nil {
				sh.Activate(data.Args)
			}
		}},
		Assets: application.AssetOptions{Handler: svc.previewHandler(application.BundledAssetFileServer(assets))},
		Mac:    application.MacOptions{ApplicationShouldTerminateAfterLastWindowClosed: true},
	})
	if err = profile.prepare(); err != nil {
		return err
	}
	logFile, err := desktopapp.OpenLog(dir)
	if err != nil {
		return err
	}
	defer logFile.Close()
	watch := newEventStream(app, logFile.Logger())
	rt, err := desktopapp.Open(dir, profile.downloads, func(delta core.Delta) {
		if sh := current.Load(); sh != nil {
			sh.Progress(delta)
			svc.compact.progress(delta)
			svc.metricsProgress(delta)
			svc.workflowProgress(delta)
			svc.aftercareProgress(delta)
			watch.emit(delta, visible.Load())
		}
	})
	if err != nil {
		return err
	}
	defer rt.Close()
	svc.runtime = rt
	svc.app = app
	svc.manager = rt.Manager
	svc.window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title: "DownPlus", URL: "/", Width: 1180, Height: 760, MinWidth: 900, MinHeight: 600, Frameless: true, EnableFileDrop: true,
	})
	svc.window.OnWindowEvent(events.Common.WindowHide, func(*application.WindowEvent) { visible.Store(false) })
	svc.window.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) { visible.Store(true); app.Event.Emit("desktop:resync") })
	sh, err := newShell(app, svc.window, dir, rt.Manager, profile.portable)
	if err != nil {
		return err
	}
	if err = rt.Plugins.SetLocale(sh.current().Locale); err != nil {
		sh.Close()
		return err
	}
	svc.shell = sh
	sh.importTorrent = svc.importTorrent
	sh.maker = &svc.maker
	// Publish the service to the event goroutine only after every observer
	// has been initialized. An optional tool cannot block normal downloads.
	start := func(name string, init func(string) (func(), error)) func() {
		stop, err := init(dir)
		if err != nil {
			slog.Warn("可选模块未启动", "module", name)
			return func() {}
		}
		return stop
	}
	stopAutomation := start("automation", svc.startAutomation)
	stopMetrics := start("metrics", svc.startMetrics)
	stopAftercare := start("aftercare", svc.startAftercare)
	stopWorkflow := start("workflow", svc.startWorkflow)
	stopPorting := start("porting", svc.startPorting)
	stopLAN := start("lan", svc.startLAN)
	current.Store(sh)
	closeAll := sync.OnceFunc(func() {
		current.Store(nil)
		stopWorkflow()
		stopAftercare()
		svc.preview.close()
		svc.closeHandoff()
		stopLAN()
		svc.closeFileCare()
		svc.closeOnlineShares()
		svc.closeDeviceLink()
		svc.maker.close()
		svc.closeFleet()
		stopPorting()
		stopAutomation()
		sh.Close()
		if err := rt.Close(); err != nil {
			slog.Error("关闭下载服务失败", "error", err)
		}
		stopMetrics()
	})
	app.OnShutdown(closeAll)
	defer closeAll()
	return app.Run()
}
