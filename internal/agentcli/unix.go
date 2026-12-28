//go:build !windows

package agentcli

import (
	"context"
	"os/exec"
)

func windowsClient(context.Context, string, string) *exec.Cmd { panic("Windows only") }
