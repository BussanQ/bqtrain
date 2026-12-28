//go:build windows || linux

package main

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"image"
	"image/png"
	"runtime"
	"sync/atomic"
	"time"

	"fyne.io/systray"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/image/draw"
)

//go:embed build/appicon.png
var desktopPNG []byte
var trayStarted atomic.Bool
var trayReady atomic.Bool
var trayRefresh = make(chan struct{}, 1)

func (a *App) localizeTray() {
	select {
	case trayRefresh <- struct{}{}:
	default:
	}
}

var notificationCount atomic.Int32

func trayIcon() []byte {
	src, err := png.Decode(bytes.NewReader(desktopPNG))
	if err != nil {
		return nil
	}
	const side = 64
	dst := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Src, nil)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, dst); err != nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		return encoded.Bytes()
	}
	// A single PNG-compressed icon in a Windows ICO directory.
	header := []byte{0, 0, 1, 0, 1, 0, side, side, 0, 0, 1, 0, 32, 0}
	header = binary.LittleEndian.AppendUint32(header, uint32(encoded.Len()))
	header = binary.LittleEndian.AppendUint32(header, 22)
	return append(header, encoded.Bytes()...)
}

func (a *App) SetMenuBar(enabled bool) {
	if !enabled {
		if trayReady.Swap(false) {
			systray.Quit()
		}
		return
	}
	if !trayStarted.CompareAndSwap(false, true) {
		return
	}
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		systray.Run(func() {
			systray.SetIcon(trayIcon())
			systray.SetTooltip("BQTrain")
			titles := a.trayTitles()
			show := systray.AddMenuItem(titles[1], "BQTrain")
			systray.SetOnTapped(func() { showMain(a.ctx) })
			newChat := systray.AddMenuItem(titles[2], "")
			models := systray.AddMenuItem(titles[3], "")
			train := systray.AddMenuItem(titles[4], "")
			monitor := systray.AddMenuItem(titles[5], "")
			systray.AddSeparator()
			runtimeEntry := systray.AddMenuItem(titles[6], "")
			config := systray.AddMenuItem(titles[7], "")
			quit := systray.AddMenuItem(titles[8], "")
			trayReady.Store(true)
			go func() {
				tick := time.NewTicker(5 * time.Second)
				defer tick.Stop()
				for {
					select {
					case <-a.ctx.Done():
						return
					case <-trayRefresh:
						if !trayReady.Load() {
							return
						}
						titles := a.trayTitles()
						for i, item := range []*systray.MenuItem{show, newChat, models, train, monitor, runtimeEntry, config, quit} {
							item.SetTitle(titles[i+1])
						}
					case <-runtimeEntry.ClickedCh:
						a.navigate("runtime", nil)
					case <-tick.C:
						if !trayReady.Load() {
							return
						}
						a.mu.Lock()
						state, l := a.state, a.local
						a.mu.Unlock()
						title := menuPhase(state)
						if l != nil && !l.ownerLocked && state.Phase == "running" {
							if progress := l.native.TrainingSummary(); progress != "" {
								title = progress
							}
						}
						title = a.menuTitle(title)
						if n := notificationCount.Load(); n > 0 {
							title += " · " + a.label("有新通知")
						}
						systray.SetTooltip("BQTrain · " + title)
					case <-show.ClickedCh:
						showMain(a.ctx)
					case <-newChat.ClickedCh:
						a.navigate("chat", map[string]string{"new": "1"})
					case <-models.ClickedCh:
						a.navigate("models", nil)
					case <-train.ClickedCh:
						a.navigate("train", nil)
					case <-monitor.ClickedCh:
						a.navigate("monitor", nil)
					case <-config.ClickedCh:
						a.navigate("settings", nil)
					case <-quit.ClickedCh:
						wails.Quit(a.ctx)
					}
				}
			}()
		}, nil)
	}()
	go func() {
		select {
		case <-a.ctx.Done():
		case <-time.After(4 * time.Second):
			if !trayReady.Load() {
				a.log("无法显示系统托盘图标，已恢复主窗口")
				showMain(a.ctx)
			}
		}
	}()
}
func (a *App) NotificationCount(n int) { notificationCount.Store(int32(max(0, min(99, n)))) }
func closeKeyWindow()                  {}
func hideFromDock(_ bool)              {}
