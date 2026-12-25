package main

import (
	"embed"
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"

	"bqtrain/internal/studio"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
)

//go:embed all:frontend/dist
var assets embed.FS

func (a *App) menuBar() *menu.Menu {
	m := menu.NewMenu()
	if runtime.GOOS == "darwin" {
		m.Append(menu.AppMenu())
	}
	nav := m.AddSubmenu("工作台")
	for _, entry := range []struct{ label, key, page string }{
		{"新建对话", "n", "chat"}, {"模型库", "1", "models"}, {"新建训练", "2", "train"},
		{"训练记录", "3", "runs"}, {"资源库", "4", "library"}, {"系统监控", "5", "monitor"}, {"设置", ",", "settings"},
	} {
		nav.AddText(entry.label, keys.CmdOrCtrl(entry.key), func(_ *menu.CallbackData) {
			p := map[string]string{}
			if entry.page == "chat" {
				p["new"] = "1"
			}
			a.navigate(entry.page, p)
		})
	}
	if runtime.GOOS == "darwin" {
		nav.AddSeparator()
		nav.AddText("关闭当前窗口", keys.CmdOrCtrl("w"), func(_ *menu.CallbackData) { closeKeyWindow() })
		m.Append(menu.EditMenu())
		m.Append(menu.WindowMenu())
	}
	return m
}
func (a *App) deepLink(raw string) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "bqtrain" || u.User != nil || (u.Path != "" && u.Path != "/") || len(raw) > 16384 {
		return
	}
	switch u.Host {
	case "chat", "models", "data", "train", "runs", "export", "recipes", "library", "tasks", "media", "settings", "monitor", "runtime", "projects", "translate", "assistants", "characters",
		"knowledge", "connectors", "skills", "prompts", "requests", "more", "studio":
		params := map[string]string{}
		for _, k := range []string{"model", "dataset", "prompt", "thread", "tab", "run", "type", "checkpoint", "search", "mode", "text", "id", "project"} {
			if v := u.Query().Get(k); v != "" {
				params[k] = v
			}
		}
		// Never start an operation or implicitly approve tools on a deep link.
		a.navigate(u.Host, params)
	}
}

// Relaunching from Finder should preserve the open thread, editor or dashboard.
func (a *App) reopen(args []string) {
	for _, arg := range args {
		if strings.HasPrefix(arg, "bqtrain://") {
			a.deepLink(arg)
			return
		}
	}
	a.mu.Lock()
	ctx := a.ctx
	a.mu.Unlock()
	showMain(ctx)
}

func main() {
	root, err := studio.Root()
	if err != nil {
		log.Fatal(err)
	}
	a := newApp(root)
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "bqtrain://") {
			a.deepLink(arg)
		}
	}
	err = wails.Run(&options.App{
		Title: "BQTrain", Width: 1370, Height: 888, MinWidth: 1010, MinHeight: 665,
		HideWindowOnClose: runtime.GOOS == "darwin",
		AssetServer:       &assetserver.Options{Assets: assets},
		BackgroundColour:  options.NewRGB(250, 250, 248),
		Bind:              []interface{}{a}, Menu: a.menuBar(),
		OnStartup: a.startup, OnBeforeClose: a.beforeClose, OnShutdown: a.shutdown,
		SingleInstanceLock: &options.SingleInstanceLock{UniqueId: "ai.bqtrain.desktop", OnSecondInstanceLaunch: func(data options.SecondInstanceData) {
			a.reopen(data.Args)
		}},
		Mac: &mac.Options{TitleBar: mac.TitleBarHiddenInset(), OnUrlOpen: a.deepLink, DisableEscapeExitsFullscreen: true,
			Preferences: &mac.Preferences{TextInteractionEnabled: mac.Enabled, TabFocusesLinks: mac.Enabled, FullscreenEnabled: mac.Enabled},
			About:       &mac.AboutInfo{Title: "BQTrain", Message: "本地模型训练与推理工作台 · 0.2.0\nGo · Wails · TypeScript · Vue 3\n使用独立安装的 Unsloth Studio 运行时"}},
	})
	if err != nil {
		log.Fatal(err)
	}
}
