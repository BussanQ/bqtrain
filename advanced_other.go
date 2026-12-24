//go:build !darwin

package main

import (
	"bqtrain/internal/studio"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
	"os"
	"path/filepath"
)

func (a *App) openAdvanced(c *studio.Client, path string) error {
	s := a.State()
	if s.Config.Remote == "" && s.ManagedLogin {
		ok, err := a.Confirm("将打开本机 Studio 网页，账号为 unsloth。是否把 BQTrain 的本地登录密码复制到剪贴板？", "网页登录")
		if err != nil {
			return err
		}
		if ok {
			key, err := os.ReadFile(filepath.Join(s.Home, "local.key"))
			if err != nil {
				return err
			}
			if err = wails.ClipboardSetText(a.ctx, string(key)); err != nil {
				return err
			}
		}
	}
	return a.External(c.Origin + path)
}
func closeAdvanced()                   {}
func (a *App) NotificationCount(_ int) {}

func (a *App) SetMenuBar(_ bool) {}
func closeKeyWindow()            {}
