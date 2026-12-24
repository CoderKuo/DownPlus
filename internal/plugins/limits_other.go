//go:build !windows && !linux && !darwin

package plugins

import "os/exec"

func configureCommand(*exec.Cmd) {}
func workerLimits() error        { return ErrDenied }
