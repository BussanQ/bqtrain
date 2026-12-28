package main

import (
	"log"
	"net/url"
	"os"
	"runtime"
	"strings"

	"bqtrain/frontend"

	"bqtrain/internal/hostenv"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/menu"
	"github.com/wailsapp/wails/v2/pkg/menu/keys"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/linux"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

func (a *App) menuBar() *menu.Menu {
	m := menu.NewMenu()
	if runtime.GOOS == "darwin" {
		m.Append(menu.AppMenu())
	}
	nav := m.AddSubmenu(a.label("工作台"))
	// The focused workbench dispatches configurable shortcuts. Fixed native
	// accelerators would bypass the user's remapping and active dialog state.
	for _, entry := range []struct{ label, page string }{
		{"新建对话", "chat"}, {"模型库", "models"}, {"新建训练", "train"},
		{"训练记录", "runs"}, {"资源库", "library"}, {"系统监控", "monitor"}, {"设置", "settings"},
	} {
		nav.AddText(a.label(entry.label), nil, func(_ *menu.CallbackData) {
			p := map[string]string{}
			if entry.page == "chat" {
				p["new"] = "1"
			}
			a.navigate(entry.page, p)
		})
	}
	if runtime.GOOS == "darwin" {
		nav.AddSeparator()
		nav.AddText(a.label("关闭当前窗口"), keys.CmdOrCtrl("w"), func(_ *menu.CallbackData) { closeKeyWindow() })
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
	case "chat",
		"models",
		"data",
		"train",
		"runs",
		"export",
		"recipes",
		"library",
		"tasks",
		"media",
		"settings",
		"monitor",
		"runtime",
		"projects",
		"translate",
		"assistants",
		"characters",
		"knowledge",
		"connectors",
		"skills",
		"prompts",
		"requests",
		"more":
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
	if e := awaitPreviousDesktop(os.Args[1:]); e != nil {
		log.Fatal(e)
	}
	background := desktopArgs(os.Args[1:])
	root, err := hostenv.Root()
	if err != nil {
		log.Fatal(err)
	}
	location, locationError := desktopWorkspaceChoice(root)
	if locationError == nil {
		root = location.Next
	}
	a := newApp(root)
	if locationError != nil {
		// An unavailable external drive must not cause a new workspace to be
		// created there, or silently start jobs belonging to the fallback.
		a.state.Phase = "error"
		a.state.Error = locationError.Error()
	}
	a.startDesktop()
	desktop := a.DesktopSettings()
	policy := linux.WebviewGpuPolicyNever
	if desktop.Active.Rendering == "on" {
		policy = linux.WebviewGpuPolicyAlways
	}
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "bqtrain://") {
			a.deepLink(arg)
		}
	}
	err = wails.Run(&options.App{
		Title: "BQTrain", Width: 1370, Height: 888, MinWidth: 1010, MinHeight: 665,
		HideWindowOnClose: desktop.Active.CloseToTray,
		DragAndDrop:       &options.DragAndDrop{EnableFileDrop: true},
		StartHidden:       background && desktop.TrayAvailable && a.pendingPage == "",
		Windows:           &windows.Options{WebviewGpuIsDisabled: desktop.Active.Rendering == "off"},
		Linux:             &linux.Options{WebviewGpuPolicy: policy},
		AssetServer:       &assetserver.Options{Assets: frontend.Assets()},
		BackgroundColour:  options.NewRGB(250, 250, 248),
		Bind:              []interface{}{a}, Menu: a.menuBar(),
		OnStartup: a.startup, OnBeforeClose: a.beforeClose, OnShutdown: a.shutdown,
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: "ai.bqtrain.desktop",
			OnSecondInstanceLaunch: func(data options.SecondInstanceData) {
				a.reopen(data.Args)
			},
		},
		Mac: &mac.Options{TitleBar: mac.TitleBarHiddenInset(), OnUrlOpen: a.deepLink, DisableEscapeExitsFullscreen: true,
			Preferences: &mac.Preferences{
				TextInteractionEnabled: mac.Enabled,
				TabFocusesLinks:        mac.Enabled,
				FullscreenEnabled:      mac.Enabled,
			},
			About: &mac.AboutInfo{
				Title:   "BQTrain",
				Message: "本地模型训练与推理工作台 · " + hostenv.AppVersion + "\nGo · Wails · TypeScript · Vue 3\nGo 本机调度 · 独立训练进程",
			}},
	})
	if err != nil {
		log.Fatal(err)
	}
}
