package native

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
	"golang.org/x/sys/unix"
)

func preventSleep(parent context.Context) (powerLease, error) {
	conn, err := dbus.ConnectSystemBus()
	if err != nil {
		return powerLease{}, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var fd dbus.UnixFD
	object := conn.Object("org.freedesktop.login1", "/org/freedesktop/login1")
	err = object.CallWithContext(ctx, "org.freedesktop.login1.Manager.Inhibit", 0, "idle", "BQTrain", "Running the local workbench", "block").
		Store(&fd)
	if err != nil {
		return powerLease{}, err
	}
	unix.CloseOnExec(int(fd))
	return powerLease{release: func() { _ = unix.Close(int(fd)) }}, nil
}
