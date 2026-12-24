//go:build darwin || linux || freebsd || netbsd || openbsd || dragonfly

package batch

import (
	"golang.org/x/sys/unix"
	"os"
)

func lock(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) }

func fileIdentity(f *os.File, cleanup bool) (fileID, error) {
	var st unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return fileID{}, err
	}
	if !cleanup && st.Nlink != 1 {
		return fileID{}, errStage
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, nil
}
