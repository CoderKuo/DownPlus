package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

func trayAvailable(context.Context) bool { return true }

type notificationCenter struct {
	service *notifications.NotificationService
}

func (n *notificationCenter) close() {
	if n.service != nil {
		n.service.ServiceShutdown()
		n.service = nil
	}
}

func (n *notificationCenter) send(sh *desktopShell, body string) error {
	if n.service == nil {
		svc := notifications.New()
		if err := svc.ServiceStartup(sh.ctx, application.ServiceOptions{}); err != nil {
			return err
		}
		n.service = svc
		if ok, err := svc.RequestNotificationAuthorization(); err != nil || !ok {
			n.close()
			return errors.New("未获系统通知权限")
		}
	}
	if sh.ctx.Err() != nil || !sh.current().Notifications {
		return nil
	}
	return n.service.SendNotification(notifications.NotificationOptions{ID: "downplus.complete", Title: "DownPlus", Body: body})
}

func loginPlist(path string) []byte {
	var b bytes.Buffer
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>com.downplus.desktop</string>
<key>ProgramArguments</key><array><string>`)
	xml.EscapeText(&b, []byte(path))
	b.WriteString(`</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>`)
	return b.Bytes()
}

func setAutoStart(enable bool) (undoChanges, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return switchOwnedFile(filepath.Join(home, "Library", "LaunchAgents", "com.downplus.desktop.plist"), loginPlist(exe), enable)
}

// Only the installed application's own bundle is registered. Its Info.plist
// declares alternate handlers. Never rewrite the signed bundle or the user's
// preferred handler for a type.
func registerBundle(bundle string, enable bool) error {
	const tool = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"
	flag := "-u"
	if enable {
		flag = "-f"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, tool, flag, bundle).Run()
}

func setAssociations(enable bool) (undoChanges, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	bundle := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if filepath.Base(bundle) != "DownPlus.app" || exe != filepath.Join(bundle, "Contents", "MacOS", "DownPlus") {
		return nil, errors.New("请从已安装的 DownPlus.app 启用关联")
	}
	if err := registerBundle(bundle, enable); err != nil {
		return nil, err
	}
	return undoChanges{func() error { return registerBundle(bundle, !enable) }}, nil
}
