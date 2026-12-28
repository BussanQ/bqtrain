package main

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"
)

// These are native application settings. No HTTP handler accepts an
// executable, launch command, registry key, startup path or shell fragment.
type DesktopOptions struct {
	Login       bool   `json:"login"`
	CloseToTray bool   `json:"closeToTray"`
	MenuBar     bool   `json:"menuBar"`
	HideDock    bool   `json:"hideDock"`
	Port        int    `json:"port"`
	Rendering   string `json:"rendering"`
}
type DesktopStatus struct {
	Saved          DesktopOptions `json:"saved"`
	Active         DesktopOptions `json:"active"`
	BoundPort      int            `json:"boundPort"`
	FixedPort      bool           `json:"fixedPort"`
	FixedRendering bool           `json:"fixedRendering"`
	Restart        bool           `json:"restart"`
	Warning        string         `json:"warning"`
	TrayAvailable  bool           `json:"trayAvailable"`
}
type desktopPreferences struct {
	sync.Mutex
	saved, active                                           DesktopOptions
	overridePort, overrideRendering, trayAvailable, running bool
	warning                                                 string
}

func defaultDesktop() DesktopOptions {
	return DesktopOptions{CloseToTray: runtime.GOOS == "darwin", MenuBar: runtime.GOOS == "darwin", Rendering: "auto"}
}
func (v DesktopOptions) validate() error {
	if err := gateway.CheckPort(v.Port); err != nil {
		return err
	}
	if v.Rendering != "auto" && v.Rendering != "on" && v.Rendering != "off" {
		return errors.New("渲染模式无效")
	}
	if v.HideDock && (runtime.GOOS != "darwin" || !v.MenuBar) {
		return errors.New("隐藏 Dock 图标前请先启用菜单栏图标")
	}
	return nil
}

const desktopConfig = "desktop.json"

func (p *desktopPreferences) load(root string) {
	v := defaultDesktop()
	if raw, e := os.ReadFile(filepath.Join(root, desktopConfig)); e == nil {
		if json.Unmarshal(raw, &v) != nil || v.validate() != nil {
			p.warning = "无法读取桌面偏好，已使用默认设置"
			v = defaultDesktop()
		}
	} else if !os.IsNotExist(e) {
		p.warning = "桌面偏好文件不可读"
	}
	p.saved, p.active = v, v
	if raw := strings.TrimSpace(os.Getenv("BQTRAIN_DESKTOP_PORT")); raw != "" {
		if n, e := strconv.Atoi(raw); e == nil && gateway.CheckPort(n) == nil {
			p.active.Port = n
			p.overridePort = true
		} else {
			p.warning = "BQTRAIN_DESKTOP_PORT 无效，已忽略"
		}
	}
	if value := os.Getenv("BQTRAIN_RENDERING"); value == "auto" || value == "on" || value == "off" {
		p.active.Rendering = value
		p.overrideRendering = true
	}
}

func (a *App) desktopPort() int {
	a.desktop.Lock()
	defer a.desktop.Unlock()
	return a.desktop.active.Port
}
func (a *App) DesktopSettings() DesktopStatus {
	a.mu.Lock()
	base := a.state.Base
	a.mu.Unlock()
	bound := 0
	if u, err := url.Parse(base); err == nil {
		if _, port, err := net.SplitHostPort(u.Host); err == nil {
			bound, _ = strconv.Atoi(port)
		}
	}
	p := &a.desktop
	p.Lock()
	defer p.Unlock()
	saved, active := p.saved, p.active
	restart := active.CloseToTray != saved.CloseToTray || !p.overrideRendering && runtime.GOOS != "darwin" && active.Rendering != saved.Rendering ||
		!p.overridePort && active.Port != saved.Port ||
		runtime.GOOS != "darwin" && (active.CloseToTray || active.Login) != (saved.CloseToTray || saved.Login)
	return DesktopStatus{
		Saved:          saved,
		Active:         active,
		BoundPort:      bound,
		Restart:        restart,
		Warning:        p.warning,
		FixedPort:      p.overridePort,
		FixedRendering: p.overrideRendering,
		TrayAvailable:  p.trayAvailable,
	}
}
func (a *App) SaveDesktopSettings(next DesktopOptions) (DesktopStatus, error) {
	if err := next.validate(); err != nil {
		return DesktopStatus{}, err
	}
	a.mu.Lock()
	root := a.state.Home
	a.mu.Unlock()
	p := &a.desktop
	p.Lock()
	if !p.running {
		p.Unlock()
		return DesktopStatus{}, errors.New("请从桌面应用修改启动设置")
	}
	previous := p.saved
	if !p.trayAvailable && runtime.GOOS != "darwin" &&
		(next.Login && !previous.Login || next.CloseToTray && !previous.CloseToTray) {
		p.Unlock()
		return DesktopStatus{}, errors.New("桌面环境没有可用的系统托盘")
	}
	save := func() error {
		raw, e := json.MarshalIndent(next, "", "  ")
		if e != nil {
			return e
		}
		if previous.Login != next.Login {
			if e = loginItem(root, next.Login); e != nil {
				return e
			}
		}
		if e = hostenv.WritePrivate(filepath.Join(root, desktopConfig), raw); e != nil {
			if previous.Login != next.Login {
				if rollback := loginItem(root, previous.Login); rollback != nil {
					return errors.Join(e, rollback)
				}
			}
			return e
		}
		p.saved = next
		p.warning = ""
		if runtime.GOOS == "darwin" {
			a.SetMenuBar(next.MenuBar)
			hideFromDock(next.MenuBar && next.HideDock)
			p.active.MenuBar, p.active.HideDock = next.MenuBar, next.HideDock
		}
		return nil
	}
	err := save()
	p.Unlock()
	return a.DesktopSettings(), err
}
func (a *App) startDesktop() {
	p := &a.desktop
	p.running = true
	p.trayAvailable = trayAvailable()
	if !p.trayAvailable && runtime.GOOS != "darwin" && (p.active.CloseToTray || p.active.Login) {
		p.warning = "未检测到可用系统托盘，已保留主窗口"
		p.active.CloseToTray, p.active.Login = false, false
	}
}
func (a *App) setupTray() {
	p := &a.desktop
	p.Lock()
	defer p.Unlock()
	if !p.running {
		return
	}
	if runtime.GOOS == "darwin" {
		a.SetMenuBar(p.active.MenuBar)
		hideFromDock(p.active.MenuBar && p.active.HideDock)
	} else if p.trayAvailable && (p.active.CloseToTray || p.active.Login) {
		a.SetMenuBar(true)
	}
}

func desktopArgs(args []string) (background bool) {
	for _, arg := range args {
		if arg == "--background" {
			background = true
		}
		if home, ok := strings.CutPrefix(arg, "--desktop-home="); ok && filepath.IsAbs(home) {
			_ = os.Setenv("BQTRAIN_HOME", home)
		}
	}
	return
}

// Display-only package hints. Never execute a command assembled from
// /etc/os-release, nor check codecs by playing media during startup.
func linuxVideoHelp(release string) string {
	ids := []string{}
	for _, line := range strings.Split(release, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok || key != "ID" && key != "ID_LIKE" {
			continue
		}
		id := strings.Trim(strings.TrimSpace(value), "\"'")
		if key == "ID" {
			ids = append([]string{id}, ids...)
		} else {
			ids = append(ids, strings.Fields(id)...)
		}
	}
	for _, name := range ids {
		switch name {
		case "debian", "ubuntu":
			return "sudo apt install gstreamer1.0-libav gstreamer1.0-plugins-good"
		case "arch":
			return "sudo pacman -S gst-libav gst-plugins-good"
		}
	}
	return ""
}
