//go:build !windows

package main

import (
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"bqtrain/internal/hostenv"
)

func desktopArg(text string) string {
	// .desktop entries interpret backslashes twice and % as a field code.
	arg := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, `$`, `\\$`, "%", "%%").Replace(text)
	return `"` + strings.ReplaceAll(arg, "\x60", "\\\\\x60") + `"`
}
func loginFile(platform, home, xdg, exe, root string) (string, string, error) {
	if !filepath.IsAbs(exe) || !filepath.IsAbs(root) || !filepath.IsAbs(home) ||
		strings.ContainsAny(exe+root, "\x00\n\r\t") {
		return "", "", errors.New("启动项需要有效的本机绝对路径")
	}
	if platform == "darwin" {
		return filepath.Join(
				home,
				"Library",
				"LaunchAgents",
				"ai.bqtrain.desktop.plist",
			), fmt.Sprintf(
				`<?xml version="1.0" encoding="UTF-8"?>
<!-- BQTrain managed login item -->
<plist version="1.0"><dict>
<key>Label</key><string>ai.bqtrain.desktop</string>
<key>ProgramArguments</key><array><string>%s</string><string>--background</string><string>--desktop-home=%s</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`,
				html.EscapeString(exe),
				html.EscapeString(root),
			), nil
	}
	if !filepath.IsAbs(xdg) {
		xdg = filepath.Join(home, ".config")
	}
	return filepath.Join(xdg, "autostart", "ai.bqtrain.desktop"), fmt.Sprintf(`[Desktop Entry]
# BQTrain managed login item
Type=Application
Name=BQTrain
Exec=%s --background %s
Terminal=false
X-GNOME-Autostart-enabled=true
`, desktopArg(exe), desktopArg("--desktop-home="+root)), nil
}

func writeLoginFile(path, contents string, enable bool) error {
	if st, e := os.Lstat(path); e == nil {
		if !st.Mode().IsRegular() || st.Size() > 32768 {
			return errors.New("启动项路径已被占用")
		}
		previous, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(previous), "BQTrain managed login item") {
			return errors.New("没有覆盖同名的自定义启动项")
		}
	} else if e != nil && !os.IsNotExist(e) {
		return e
	} else if !enable {
		return nil
	}
	if !enable {
		return os.Remove(path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	return hostenv.WritePrivate(path, []byte(contents))
}
func loginItem(root string, enable bool) error {
	home, e := os.UserHomeDir()
	if e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	path, data, e := loginFile(runtime.GOOS, home, os.Getenv("XDG_CONFIG_HOME"), exe, root)
	if e != nil {
		return e
	}
	return writeLoginFile(path, data, enable)
}
