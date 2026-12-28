//go:build windows

package agentcli

import (
	"context"
	"os/exec"
	"syscall"
)

func windowsClient(ctx context.Context, shell, command string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, shell)
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /v:off /c "` + command + `"`}
	return cmd
}
