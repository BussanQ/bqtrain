package native

import (
	"fmt"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

const workspaceReadFlag = 0

func workspaceIdentity(f *os.File) (string, error) {
	var st windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &st); err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", st.VolumeSerialNumber, uint64(st.FileIndexHigh)<<32|uint64(st.FileIndexLow)), nil
}
func workspaceFileID(info os.FileInfo) string {
	return fmt.Sprintf("%x", info.Sys().(*syscall.Win32FileAttributeData).CreationTime.Nanoseconds())
}
