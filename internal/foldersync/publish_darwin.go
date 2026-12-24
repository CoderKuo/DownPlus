package foldersync

import (
	"os"

	"golang.org/x/sys/unix"
)

func publish(dir *os.File, temp, name string) error {
	fd := int(dir.Fd())
	err := unix.RenameatxNp(fd, temp, fd, name, unix.RENAME_EXCL)
	if err == unix.EINVAL || err == unix.ENOTSUP || err == unix.ENOSYS {
		return unix.Linkat(fd, temp, fd, name, 0)
	}
	return err
}
