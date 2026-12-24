//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

var diskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")
var getDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

func localDiskSpace(path string) (uint64, uint64, error) {
	root := path
	if len(path) >= 3 && path[1] == ':' {
		root = path[:3]
	}
	rootPtr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return 0, 0, err
	}
	if kind, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(rootPtr))); kind == 4 {
		return 0, 0, syscall.EINVAL
	}
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, 0, err
	}
	var free, total, totalFree uint64
	r, _, callErr := diskFreeSpaceEx.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&free)), uintptr(unsafe.Pointer(&total)), uintptr(unsafe.Pointer(&totalFree)))
	if r == 0 {
		return 0, 0, callErr
	}
	return free, total, nil
}
