package main

import (
	"os"
	"os/exec"
)

func startSuccessor(executable string, args []string) error {
	cmd := exec.Command(executable, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}
