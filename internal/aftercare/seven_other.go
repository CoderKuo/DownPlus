//go:build !windows

package aftercare

import "os/exec"

func quietWindow(*exec.Cmd) {}
