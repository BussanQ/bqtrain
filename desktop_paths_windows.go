package main

import (
	"errors"
	"path/filepath"
	"time"

	"bqtrain/internal/hostenv"

	"golang.org/x/sys/windows"
)

// Only a local, explicit Wails action can display this fixed UAC prompt.
// Neither the registry path, executable nor arguments are data from the UI.
func (a *App) EnableWindowsLongPaths() error {
	if !a.workspacePicker.TryLock() {
		return errors.New("正在处理桌面设置")
	}
	defer a.workspacePicker.Unlock()
	if hostenv.WindowsPathState() != "disabled" {
		return errors.New("请先刷新 Windows 长路径状态")
	}
	ok, e := a.Confirm(a.label("允许 Windows 为支持长路径的应用启用长文件路径？系统将请求管理员授权。此设置影响整台电脑，可能需要重启。"), a.label("启用 Windows 长路径？"))
	if e != nil || !ok {
		return e
	}
	system, e := windows.GetSystemDirectory()
	if e != nil {
		return e
	}
	exe, e := windows.UTF16PtrFromString(filepath.Join(system, "reg.exe"))
	if e != nil {
		return e
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	params, _ := windows.UTF16PtrFromString(
		`ADD HKLM\SYSTEM\CurrentControlSet\Control\FileSystem /v LongPathsEnabled /t REG_DWORD /d 1 /f`,
	)
	if e = windows.ShellExecute(0, verb, exe, params, nil, windows.SW_SHOWNORMAL); e != nil {
		return errors.New("未获管理员授权或未能启动 Windows 设置工具")
	}
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		if hostenv.WindowsPathState() == "enabled" {
			return nil
		}
		select {
		case <-a.ctx.Done():
			return a.ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("尚未检测到长路径设置生效，请检查系统策略并刷新")
}
