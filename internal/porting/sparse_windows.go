//go:build windows

package porting

import (
	"os"

	"golang.org/x/sys/windows"
)

// Do not let a high remote block offset force a huge zero-filled allocation.
func markSparse(f *os.File) bool {
	var returned uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), windows.FSCTL_SET_SPARSE, nil, 0, nil, 0, &returned, nil) == nil
}
