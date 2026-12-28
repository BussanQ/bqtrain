package native

import (
	"context"
	"os"
	"os/exec"
	"strconv"
)

func preventSleep(parent context.Context) (powerLease, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, "/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		cancel()
		return powerLease{}, err
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	return powerLease{release: func() { cancel(); <-done }, done: done}, nil
}
