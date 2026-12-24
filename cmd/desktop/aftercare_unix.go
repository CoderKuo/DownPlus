//go:build darwin || linux

package main

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

func aftercarePower(ctx context.Context, action string) error {
	var linux, mac string
	switch action {
	case "hibernate":
		linux, mac = "hibernate", `tell application "System Events" to sleep`
	case "shutdown":
		linux, mac = "poweroff", `tell application "System Events" to shut down`
	default:
		return errors.New("无效的电源操作")
	}
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", mac).Run()
	}
	return exec.CommandContext(ctx, "/usr/bin/systemctl", "--no-ask-password", linux).Run()
}
