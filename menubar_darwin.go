package main

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Cocoa
#include <stdlib.h>
int BQCopyPNG(const void *data, size_t count);
void BQBadge(int count);
void BQCloseKeyWindow(void);
void BQMenuEnabled(int value);
void BQDockVisibility(int value);
void BQMenuTitle(const char *title);
void BQMenuLabels(const char *json);
*/
import "C"

import (
	"encoding/json"
	"sync/atomic"
	"unsafe"

	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

func trayAvailable() bool { return true }
func hideFromDock(hide bool) {
	if hide {
		C.BQDockVisibility(1)
	} else {
		C.BQDockVisibility(0)
	}
}

func closeKeyWindow() { C.BQCloseKeyWindow() }

var menuApp atomic.Pointer[App]
var readingMenu atomic.Bool

func (a *App) localizeTray() {
	raw, _ := json.Marshal(a.trayTitles())
	titles := C.CString(string(raw))
	defer C.free(unsafe.Pointer(titles))
	C.BQMenuLabels(titles)
}
func (a *App) SetMenuBar(enabled bool) {
	if enabled {
		a.localizeTray()
		menuApp.Store(a)
		C.BQMenuEnabled(1)
	} else if menuApp.CompareAndSwap(a, nil) {
		C.BQMenuEnabled(0)
	}
}

//export BQMenuAction
func BQMenuAction(tag C.int) {
	a := menuApp.Load()
	if a == nil {
		return
	}
	// AppKit invokes this from its event loop. Keep all network work off it.
	go func() {
		switch int(tag) {
		case 0:
			if !readingMenu.CompareAndSwap(false, true) {
				return
			}
			defer readingMenu.Store(false)
			a.mu.Lock()
			s, l := a.state, a.local
			a.mu.Unlock()
			title := menuPhase(s)
			if s.Phase == "running" && l != nil && !l.ownerLocked {
				if status := l.native.TrainingSummary(); status != "" {
					title = status
				}
			}
			if menuApp.Load() != a {
				return
			}
			value := C.CString(a.menuTitle(title))
			defer C.free(unsafe.Pointer(value))
			C.BQMenuTitle(value)
		case 1:
			showMain(a.ctx)
		case 2:
			a.navigate("chat", map[string]string{"new": "1"})
		case 3:
			a.navigate("models", nil)
		case 4:
			a.navigate("train", nil)
		case 5:
			a.navigate("monitor", nil)
		case 6:
			a.navigate("runtime", nil)
		case 7:
			a.navigate("settings", nil)
		case 8:
			wails.Quit(a.ctx)
		}
	}()
}

func (a *App) NotificationCount(count int) { C.BQBadge(C.int(max(0, min(count, 99)))) }
func copyImagePNG(raw []byte) error {
	if len(raw) == 0 || C.BQCopyPNG(unsafe.Pointer(&raw[0]), C.size_t(len(raw))) == 0 {
		return imageClipboardUnavailable
	}
	return nil
}
