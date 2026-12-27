package hostenv

import (
	"os/exec"
	"strconv"
	"syscall"
)

func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}
func interrupt(cmd *exec.Cmd) { killGroup(cmd) }
func killGroup(cmd *exec.Cmd) {
	clean := exec.Command("taskkill", "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
	isolate(clean)
	if clean.Run() != nil {
		_ = cmd.Process.Kill()
	}
}
