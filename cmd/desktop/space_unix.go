//go:build !windows

package main

import "syscall"

func localDiskSpace(path string) (uint64, uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	// Common NFS, CIFS and SMB2 filesystem magic values. Never report remote storage as local capacity.
	switch uint64(stat.Type) {
	case 0x6969, 0xFF534D42, 0xFE534D42:
		return 0, 0, syscall.EINVAL
	}
	return stat.Bavail * uint64(stat.Bsize), stat.Blocks * uint64(stat.Bsize), nil
}
