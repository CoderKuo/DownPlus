package httpengine

import (
	"os"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsNoSpace(t *testing.T) {
	for _, code := range []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL, windows.ERROR_DISK_QUOTA_EXCEEDED} {
		err := writeFailure(&os.PathError{Op: "write", Path: "file.part", Err: code})
		issue(t, err, "io")
		if err.Error() != noSpace().Error() {
			t.Errorf("%v: %v", code, err)
		}
	}
	if diskFull(windows.ERROR_ACCESS_DENIED) {
		t.Fatal("misclassified a permission error as disk full")
	}
}
