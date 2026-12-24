package httpengine

import (
	"os"

	"golang.org/x/sys/unix"
)

func reserveFile(f *os.File, total, allocated int64) error {
	// F_PEOFPOSMODE adds bytes at physical EOF, not logical EOF.
	store := unix.Fstore_t{Flags: unix.F_ALLOCATEALL, Posmode: unix.F_PEOFPOSMODE, Length: total - allocated}
	return allocationResult(unix.FcntlFstore(f.Fd(), unix.F_PREALLOCATE, &store))
}
