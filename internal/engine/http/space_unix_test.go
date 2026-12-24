//go:build linux || darwin

package httpengine

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func TestUnixAllocationErrors(t *testing.T) {
	for _, code := range []error{unix.ENOSPC, unix.EDQUOT} {
		err := writeFailure(&os.PathError{Op: "allocate", Err: allocationResult(code)})
		issue(t, err, "io")
		if err.Error() != noSpace().Error() {
			t.Errorf("%v: %v", code, err)
		}
	}
	if !errors.Is(allocationResult(unix.EOPNOTSUPP), errors.ErrUnsupported) || allocationResult(unix.EIO) != unix.EIO {
		t.Fatal("only unsupported operations should fall back to a free-space check")
	}
}
