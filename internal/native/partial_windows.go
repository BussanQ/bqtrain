package native

import (
	"os"

	"golang.org/x/sys/windows"
)

func privatePartialHandle(f *os.File) bool {
	var data windows.ByHandleFileInformation
	return windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &data) == nil && data.NumberOfLinks == 1
}
