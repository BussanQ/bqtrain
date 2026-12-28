package desktopprofile

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Application interface {
	Directory() string
	Installed() bool
	Running(context.Context) (bool, error)
	Open(context.Context) error
	Quit(context.Context) error
}

type Local struct{ dir, app string }

func exists(path string) bool { _, err := os.Stat(path); return err == nil }
func Discover() (Application, error) {
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(home) {
		return nil, ErrData
	}
	var root, exe string
	switch runtime.GOOS {
	case "darwin":
		root = filepath.Join(home, "Library", "Application Support", "Claude-3p")
		for _, path := range []string{"/Applications/Claude.app", filepath.Join(home, "Applications", "Claude.app")} {
			if exists(filepath.Join(path, "Contents", "MacOS", "Claude")) {
				exe = path
				break
			}
		}
	case "windows":
		local := os.Getenv("LOCALAPPDATA")
		if !filepath.IsAbs(local) {
			local = filepath.Join(home, "AppData", "Local")
		}
		root = filepath.Join(local, "Claude-3p")
		exe = filepath.Join(local, "AnthropicClaude", "Update.exe")
		store := filepath.Join(local, "Packages", "Claude_pzs8sxrjxfjjc")
		if !exists(exe) {
			exe = ""
			if exists(store) {
				exe = "store"
				root = filepath.Join(store, "LocalCache", "Local", "Claude-3p")
			}
		}
	case "linux":
		xdg := os.Getenv("XDG_CONFIG_HOME")
		if !filepath.IsAbs(xdg) {
			xdg = filepath.Join(home, ".config")
		}
		root = filepath.Join(xdg, "Claude-3p")
		exe, _ = exec.LookPath("claude-desktop")
	default:
		return nil, errors.New("当前系统不支持此桌面客户端")
	}
	return &Local{dir: filepath.Join(root, "configLibrary"), app: exe}, nil
}
func (l *Local) Directory() string { return l.dir }
func (l *Local) Installed() bool   { return l.app != "" }
func shellWin(ctx context.Context, command string) *exec.Cmd {
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	return exec.CommandContext(ctx, exe, "-NoProfile", "-NonInteractive", "-Command", command)
}

const windowsGUI = `Get-Process -Name Claude -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowHandle -ne 0 }`

func (l *Local) Running(parent context.Context) (bool, error) {
	ctx, stop := context.WithTimeout(parent, 5*time.Second)
	defer stop()
	if runtime.GOOS == "windows" {
		cmd := shellWin(ctx, windowsGUI+` | Select-Object -First 1 -ExpandProperty Id; exit 0`)
		out, e := cmd.Output()
		if e != nil {
			return false, errors.New("无法检查 Claude Desktop 状态")
		}
		return strings.TrimSpace(string(out)) != "", nil
	}
	name := "Claude"
	if runtime.GOOS == "linux" {
		name = "claude-desktop"
	}
	cmd := exec.CommandContext(ctx, "/usr/bin/pgrep", "-x", name)
	if e := cmd.Run(); e != nil {
		if v, ok := e.(*exec.ExitError); ok && v.ExitCode() == 1 {
			return false, nil
		}
		return false, errors.New("无法检查 Claude Desktop 状态")
	}
	return true, nil
}

func (l *Local) Open(ctx context.Context) error {
	if !l.Installed() {
		return errors.New("未检测到 Claude Desktop")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(ctx, "/usr/bin/open", "-a", l.app)
	case "windows":
		if l.app == "store" {
			cmd = shellWin(
				ctx,
				`$app=Get-StartApps | Where-Object { $_.AppId -like 'Claude_pzs8sxrjxfjjc!*' } | Select-Object -First 1; if ($null -eq $app) { exit 1 }; Start-Process ('shell:AppsFolder\\'+$app.AppId)`,
			)
		} else {
			cmd = exec.CommandContext(ctx, l.app, "--processStart", "claude.exe")
		}
	default:
		cmd = exec.Command(l.app)
		if e := cmd.Start(); e != nil {
			return e
		}
		go func() { _ = cmd.Wait() }()
		return nil
	}
	return cmd.Run()
}
func (l *Local) Quit(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.CommandContext(
			ctx,
			"/usr/bin/osascript",
			"-e",
			`tell application id "com.anthropic.claudefordesktop" to quit`,
		)
	case "windows":
		cmd = shellWin(ctx, windowsGUI+` | ForEach-Object { [void]$_.CloseMainWindow() }`)
	default:
		return errors.New("请先在桌面客户端保存工作并退出，再重试切换")
	}
	if e := cmd.Run(); e != nil {
		return errors.New("请先在桌面客户端保存工作并退出，再重试切换")
	}
	for ctx.Err() == nil {
		if running, err := l.Running(ctx); err == nil && !running {
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(250 * time.Millisecond):
		}
	}
	return errors.New("桌面客户端仍在运行，未更改配置")
}
