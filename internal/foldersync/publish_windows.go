package foldersync

import (
	"errors"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Rename relative to the open directory, including on SMB servers without
// hard-link support. FileRenameInformation with ReplaceIfExists=0 fails if
// anyone else published the same name while the file was being copied.
func publish(dir *os.File, temp, name string) error {
	rel, err := windows.NewNTUnicodeString(temp)
	if err != nil {
		return err
	}
	attrs := windows.OBJECT_ATTRIBUTES{RootDirectory: windows.Handle(dir.Fd()), ObjectName: rel}
	attrs.Length = uint32(unsafe.Sizeof(attrs))
	var file windows.Handle
	var status windows.IO_STATUS_BLOCK
	err = windows.NtCreateFile(&file, windows.DELETE, &attrs, &status, nil, 0,
		windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(file)
	var info struct {
		ReplaceIfExists uint32
		RootDirectory   windows.Handle
		FileNameLength  uint32
		FileName        [256]uint16
	}
	filename, err := windows.UTF16FromString(name)
	if err != nil || len(filename) > len(info.FileName) {
		return os.ErrInvalid
	}
	info.RootDirectory = attrs.RootDirectory
	info.FileNameLength = uint32(2 * (len(filename) - 1))
	copy(info.FileName[:], filename)
	// Windows requires at least a full FILE_RENAME_INFORMATION, even for
	// one-character names whose data ends before the struct padding.
	size := uint32(unsafe.Sizeof(info))
	err = windows.NtSetInformationFile(file, &status, (*byte)(unsafe.Pointer(&info)), size, windows.FileRenameInformation)
	if errors.Is(err, windows.STATUS_OBJECT_NAME_COLLISION) {
		return os.ErrExist
	}
	return err
}
