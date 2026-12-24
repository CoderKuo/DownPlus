package filecare

import (
	"os"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isLink(info os.FileInfo) bool {
	data := info.Sys().(*syscall.Win32FileAttributeData)
	return data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func fileAllocation(root *os.Root, name string, info os.FileInfo) (fileKey, int64, error) {
	f, err := root.Open(name)
	if err != nil {
		return fileKey{}, 0, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var data windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &data); err != nil {
		return fileKey{}, 0, err
	}
	if data.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		return fileKey{}, 0, os.ErrInvalid
	}
	// FILE_STANDARD_INFO starts with two LARGE_INTEGER fields followed by
	// the link count and flags. AllocationSize accounts for sparse files.
	var standard struct {
		AllocationSize, EndOfFile int64
		NumberOfLinks             uint32
		DeletePending, Directory  byte
		Padding                   [2]byte
	}
	if err := windows.GetFileInformationByHandleEx(h, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&standard)), uint32(unsafe.Sizeof(standard))); err != nil {
		return fileKey{}, 0, err
	}
	if standard.EndOfFile != info.Size() {
		return fileKey{}, 0, os.ErrInvalid
	}
	return fileKey{uint64(data.VolumeSerialNumber), uint64(data.FileIndexHigh)<<32 | uint64(data.FileIndexLow)}, standard.AllocationSize, nil
}
