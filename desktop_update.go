package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/process"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

// Wait for the previous single-instance lock and workspace handle to be
// released. A handoff carries a process ID only, never a path or command.
const predecessor = "--bqtrain-predecessor="

func awaitPreviousDesktop(args []string) error {
	if len(args) != 1 || !strings.HasPrefix(args[0], predecessor) {
		return nil
	}
	value, e := strconv.ParseInt(strings.TrimPrefix(args[0], predecessor), 10, 32)
	if e != nil || value < 1 || int(value) == os.Getpid() {
		return errors.New("无效的旧版应用进程标识")
	}
	until := time.Now().Add(time.Minute)
	for time.Now().Before(until) {
		live, err := process.PidExists(int32(value))
		if err != nil {
			return err
		}
		if !live {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errors.New("原程序仍在运行，请退出后从更新目录打开新版本")
}

func (a *App) OpenApplicationUpdate(tag string) error {
	a.mu.Lock()
	local, ctx := a.local, a.ctx
	a.mu.Unlock()
	if local == nil {
		return errWorkspaceOwner
	}
	installation, e := local.bench.InstalledApplication(ctx, tag, true)
	if e != nil {
		return e
	}
	return openDirectory(installation.Directory)
}

func (a *App) StartApplicationUpdate(tag string) error {
	if !a.switching.CompareAndSwap(false, true) {
		return errors.New("正在切换应用版本")
	}
	accepted := false
	defer func() {
		if !accepted {
			a.switching.Store(false)
		}
	}()
	a.mu.Lock()
	local, ctx := a.local, a.ctx
	a.mu.Unlock()
	if local == nil || !local.native.OwnerActive() {
		return errWorkspaceOwner
	}
	if local.bench.Busy() {
		return errors.New("仍有任务在运行，请完成或停止后再切换版本")
	}
	ok, e := a.Confirm(a.label("将退出当前版本并打开校验通过的新版本。旧程序会保留，桌面快捷方式和登录启动项不会自动更改。"), a.label("启动 BQTrain 新版本？"))
	if e != nil {
		return e
	}
	if !ok {
		return nil
	}
	installation, e := local.bench.InstalledApplication(ctx, tag, true)
	if e != nil {
		return e
	}
	if local.bench.Busy() || !local.native.OwnerActive() {
		return errors.New("工作区状态已变化，请重新检查后再切换")
	}
	cmd := exec.Command(installation.Executable, predecessor+strconv.Itoa(os.Getpid()))
	cmd.Dir = installation.Directory
	if e = cmd.Start(); e != nil {
		return e
	}
	_ = cmd.Process.Release()
	accepted = true
	wails.Quit(ctx)
	return nil
}
