package native

import (
	"context"
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
)

func preventSleep(parent context.Context) (powerLease, error) {
	ctx, cancel := context.WithCancel(parent)
	ready := make(chan error, 1)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(done)
		proc := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")
		const continuous = 0x80000000
		const systemRequired = 0x00000001
		if ok, _, _ := proc.Call(continuous | systemRequired); ok == 0 {
			ready <- errors.New("Windows 未授予电源请求")
			return
		}
		ready <- nil
		<-ctx.Done()
		proc.Call(continuous)
	}()
	if err := <-ready; err != nil {
		cancel()
		return powerLease{}, err
	}
	return powerLease{release: func() { cancel(); <-done }, done: done}, nil
}
