package aftercare

import (
	"os/exec"
	"syscall"
)

func quietWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
