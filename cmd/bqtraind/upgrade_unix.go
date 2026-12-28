//go:build !windows

package main

import (
	"os"
	"syscall"
)

func startSuccessor(executable string, args []string) error {
	return syscall.Exec(executable, append([]string{executable}, args...), os.Environ())
}
