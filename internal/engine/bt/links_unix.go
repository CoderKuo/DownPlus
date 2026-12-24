//go:build unix

package bt

import (
	"os"
	"syscall"
)

func singleLink(_ *os.File, st os.FileInfo) bool {
	sys, ok := st.Sys().(*syscall.Stat_t)
	return ok && sys.Nlink == 1
}
