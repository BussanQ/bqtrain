//go:build !windows && !darwin && !linux

package native

import (
	"context"
	"errors"
)

func preventSleep(context.Context) (powerLease, error) {
	return powerLease{}, errors.New("当前系统不支持")
}
