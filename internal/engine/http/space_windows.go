//go:build windows

package httpengine

import (
	"errors"
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func allocatedBytes(f *os.File, st os.FileInfo) int64 {
	// FILE_STANDARD_INFO starts with AllocationSize. For sparse or compressed
	// files, FILE_COMPRESSION_INFO gives the actual bytes on disk instead.
	class, size := uint32(windows.FileStandardInfo), uint32(24)
	if attrs, ok := st.Sys().(*syscall.Win32FileAttributeData); ok && attrs.FileAttributes&(windows.FILE_ATTRIBUTE_SPARSE_FILE|windows.FILE_ATTRIBUTE_COMPRESSED) != 0 {
		class, size = windows.FileCompressionInfo, 16
	}
	var info [3]int64
	if err := windows.GetFileInformationByHandleEx(windows.Handle(f.Fd()), class, (*byte)(unsafe.Pointer(&info)), size); err == nil && info[0] >= 0 {
		return info[0]
	}
	return st.Size()
}

func reserveFile(f *os.File, total, _ int64) error {
	// FILE_ALLOCATION_INFO is a single LARGE_INTEGER. Unlike FileEndOfFileInfo
	// it reserves clusters without extending EOF or marking any data valid.
	err := windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileAllocationInfo, (*byte)(unsafe.Pointer(&total)), uint32(unsafe.Sizeof(total)))
	switch err {
	case windows.ERROR_NOT_SUPPORTED, windows.ERROR_INVALID_FUNCTION, windows.ERROR_INVALID_PARAMETER, windows.ERROR_CALL_NOT_IMPLEMENTED:
		return errors.ErrUnsupported
	}
	return err
}

func diskFull(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL) || errors.Is(err, windows.ERROR_DISK_QUOTA_EXCEEDED)
}

func availableSpace(dir string) (uint64, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
	return free, err
}
