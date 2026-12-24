package bt

import (
	"os"

	"golang.org/x/sys/windows"
)

func singleLink(f *os.File, _ os.FileInfo) bool {
	var st windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &st) == nil && st.NumberOfLinks == 1
}
