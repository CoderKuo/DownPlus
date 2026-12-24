package foldersync

import (
	"os"

	"golang.org/x/sys/unix"
)

func publish(dir *os.File, temp, name string) error {
	fd := int(dir.Fd())
	err := unix.Renameat2(fd, temp, fd, name, unix.RENAME_NOREPLACE)
	if err == unix.EINVAL || err == unix.EOPNOTSUPP || err == unix.ENOSYS {
		return unix.Linkat(fd, temp, fd, name, 0)
	}
	return err
}
