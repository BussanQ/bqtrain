//go:build darwin && cgo

package desktopctl

/*
#cgo CFLAGS: -fblocks
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework CoreGraphics -framework ScreenCaptureKit
#include <stdlib.h>
int bqDesktopAccess(int ask);
char *bqWindowList(void);
unsigned char *bqCaptureWindow(long long wid,int pid,int *length);
int bqControlWindow(long long wid,int pid,const char *action,int x,int y,int delta,const char *text,const char *key);
int bqDesktopCorner(void);
*/
import "C"
import (
	"context"
	"encoding/json"
	"unsafe"
)

func (System) Permissions(request string) Status {
	var ask C.int
	switch request {
	case "screen":
		ask = 1
	case "input":
		ask = 2
	}
	bits := int(C.bqDesktopAccess(ask))
	s := Status{Available: bits&4 != 0, Screen: bits&1 != 0, Input: bits&2 != 0}
	if !s.Available {
		s.Reason = "单窗口截图需要 macOS 14 或更高版本"
	}
	return s
}
func (System) Windows(ctx context.Context) ([]Window, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	p := C.bqWindowList()
	if p == nil {
		return nil, ErrPermission
	}
	defer C.free(unsafe.Pointer(p))
	var rows []Window
	if e := json.Unmarshal([]byte(C.GoString(p)), &rows); e != nil {
		return nil, e
	}
	return rows, nil
}
func (System) Capture(ctx context.Context, w Window) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	var n C.int
	p := C.bqCaptureWindow(C.longlong(w.ID), C.int(w.PID), &n)
	if p == nil {
		return nil, ErrChanged
	}
	defer C.free(unsafe.Pointer(p))
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if n <= 0 || n > 64<<20 {
		return nil, ErrPermission
	}
	return C.GoBytes(unsafe.Pointer(p), n), nil
}
func (System) Perform(ctx context.Context, w Window, ev Event) error {
	if e := ctx.Err(); e != nil {
		return e
	}
	a, t, k := C.CString(ev.Action), C.CString(ev.Text), C.CString(ev.Key)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(t))
	defer C.free(unsafe.Pointer(k))
	if C.bqControlWindow(C.longlong(w.ID), C.int(w.PID), a, C.int(ev.X), C.int(ev.Y), C.int(ev.Delta), t, k) != 1 {
		return ErrChanged
	}
	return nil
}
func (System) Corner() bool { return C.bqDesktopCorner() != 0 }
