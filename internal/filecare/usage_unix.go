//go:build !windows

package filecare

import (
	"os"
	"syscall"
)

func isLink(info os.FileInfo) bool { return info.Mode()&os.ModeSymlink != 0 }

func fileAllocation(_ *os.Root, _ string, info os.FileInfo) (fileKey, int64, error) {
	st := info.Sys().(*syscall.Stat_t)
	return fileKey{uint64(st.Dev), uint64(st.Ino)}, int64(st.Blocks) * 512, nil
}
