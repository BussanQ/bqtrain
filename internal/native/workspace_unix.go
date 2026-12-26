//go:build unix

package native

import (
	"fmt"
	"os"
	"syscall"
)

const workspaceReadFlag = syscall.O_NONBLOCK

func workspaceIdentity(f *os.File) (string, error) {
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	return workspaceFileID(info), nil
}
func workspaceFileID(info os.FileInfo) string {
	st := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", uint64(st.Dev), uint64(st.Ino))
}
