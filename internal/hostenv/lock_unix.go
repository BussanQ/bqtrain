//go:build !windows

package hostenv

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockFile(f *os.File) error { return unix.Flock(int(f.Fd()), unix.LOCK_NB|unix.LOCK_EX) }
