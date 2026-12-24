package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func aftercarePower(ctx context.Context, action string) error {
	var args []string
	switch action {
	case "hibernate":
		args = []string{"/h"}
	case "shutdown":
		args = []string{"/s", "/t", "0"}
	default:
		return errors.New("无效的电源操作")
	}
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(dir, "shutdown.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
