package main

/*
#include <stdlib.h>
void BQCloseKeyWindow(void);
void BQMenuEnabled(int value);
void BQMenuTitle(const char *title);
*/
import "C"

import (
	"context"
	"sync/atomic"
	"time"
	"unsafe"

	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

func closeKeyWindow() { C.BQCloseKeyWindow() }

var menuApp atomic.Pointer[App]
var readingMenu atomic.Bool

func (a *App) SetMenuBar(enabled bool) {
	if enabled {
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
			s, c := a.state, a.client
			a.mu.Unlock()
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Second)
			defer cancel()
			title := menuPhase(s)
			if s.Phase == "running" && c != nil {
				if status := trainingSummary(ctx, c); status != "" {
					title = status
				}
			}
			if menuApp.Load() != a {
				return
			}
			value := C.CString(title)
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
