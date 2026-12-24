//go:build linux || darwin

package httpengine

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func allocatedBytes(_ *os.File, st os.FileInfo) int64 {
	// st_blocks includes reserved extents beyond EOF and excludes holes.
	if info, ok := st.Sys().(*syscall.Stat_t); ok && info.Blocks >= 0 {
		return info.Blocks * 512
	}
	return st.Size()
}

func allocationResult(err error) error {
	if err == unix.EOPNOTSUPP || err == unix.ENOTSUP || err == unix.ENOSYS || err == unix.EINVAL || err == unix.ENOTTY {
		return errors.ErrUnsupported
	}
	return err
}

func diskFull(err error) bool {
	return errors.Is(err, unix.ENOSPC) || errors.Is(err, unix.EDQUOT)
}

func availableSpace(dir string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return 0, err
	}
	return uint64(st.Bavail) * uint64(st.Bsize), nil
}
