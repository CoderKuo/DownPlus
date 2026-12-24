package httpengine

import (
	"os"

	"golang.org/x/sys/unix"
)

func reserveFile(f *os.File, total, _ int64) error {
	// Reserve the entire range, including holes before the last segment.
	// KEEP_SIZE keeps unconfirmed contiguous tails distinguishable on resume.
	return allocationResult(unix.Fallocate(int(f.Fd()), unix.FALLOC_FL_KEEP_SIZE, 0, total))
}
