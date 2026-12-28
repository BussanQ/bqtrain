//go:build windows && (amd64 || arm64)

package desktopctl

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var user32 = windows.NewLazySystemDLL("user32.dll")
var gdi32 = windows.NewLazySystemDLL("gdi32.dll")
var (
	getTitle      = user32.NewProc("GetWindowTextW")
	minimized     = user32.NewProc("IsIconic")
	getClient     = user32.NewProc("GetClientRect")
	toScreen      = user32.NewProc("ClientToScreen")
	toClient      = user32.NewProc("ScreenToClient")
	getCursor     = user32.NewProc("GetCursorPos")
	getScreen     = user32.NewProc("GetSystemMetrics")
	activate      = user32.NewProc("SetForegroundWindow")
	pointWindow   = user32.NewProc("WindowFromPoint")
	ancestor      = user32.NewProc("GetAncestor")
	message       = user32.NewProc("PostMessageW")
	getDC         = user32.NewProc("GetDC")
	releaseDC     = user32.NewProc("ReleaseDC")
	printClient   = user32.NewProc("SendMessageTimeoutW")
	createDC      = gdi32.NewProc("CreateCompatibleDC")
	deleteDC      = gdi32.NewProc("DeleteDC")
	createSection = gdi32.NewProc("CreateDIBSection")
	selectObject  = gdi32.NewProc("SelectObject")
	deleteObject  = gdi32.NewProc("DeleteObject")
)

type point struct{ X, Y int32 }
type dibHeader struct {
	Size               uint32
	W, H               int32
	Planes, Bits       uint16
	Compression, Bytes uint32
	XPels, YPels       int32
	Used, Important    uint32
}

func windowInfo(h windows.HWND) (Window, error) {
	id := uintptr(h)
	if h == 0 || !windows.IsWindowVisible(h) {
		return Window{}, ErrChanged
	}
	if icon, _, _ := minimized.Call(id); icon != 0 {
		return Window{}, ErrChanged
	}
	var pid uint32
	if _, e := windows.GetWindowThreadProcessId(h, &pid); e != nil || pid == 0 || int(pid) == os.Getpid() {
		return Window{}, ErrChanged
	}
	process, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return Window{}, ErrChanged
	}
	defer windows.CloseHandle(process)
	var text [1024]uint16
	n := uint32(len(text))
	if e = windows.QueryFullProcessImageName(process, 0, &text[0], &n); e != nil {
		return Window{}, ErrChanged
	}
	app := windows.UTF16ToString(text[:n])
	var rect windows.Rect
	if ok, _, _ := getClient.Call(id, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		return Window{}, ErrChanged
	}
	var origin point
	if ok, _, _ := toScreen.Call(id, uintptr(unsafe.Pointer(&origin))); ok == 0 {
		return Window{}, ErrChanged
	}
	length, _, _ := getTitle.Call(id, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	if length == 0 {
		return Window{}, ErrChanged
	}
	w := Window{
		ID:     int64(h),
		PID:    int(pid),
		App:    strings.ToLower(app),
		Name:   filepath.Base(app),
		Title:  windows.UTF16ToString(text[:length]),
		X:      int(origin.X),
		Y:      int(origin.Y),
		Width:  int(rect.Right),
		Height: int(rect.Bottom),
	}
	if !w.Valid() {
		return Window{}, ErrChanged
	}
	return w, nil
}

var enumerate = windows.NewCallback(func(h windows.HWND, p unsafe.Pointer) uintptr {
	list := (*[]Window)(p)
	if win, e := windowInfo(h); e == nil {
		*list = append(*list, win)
	}
	if len(*list) >= 512 {
		return 0
	}
	return 1
})

func (System) Permissions(string) Status {
	return Status{Available: true, Screen: true, Input: true}
}
func (System) Windows(ctx context.Context) ([]Window, error) {
	rows := []Window{}
	if e := windows.EnumWindows(enumerate, unsafe.Pointer(&rows)); e != nil && len(rows) == 0 {
		return nil, e
	}
	return rows, ctx.Err()
}
func (System) Capture(ctx context.Context, w Window) ([]byte, error) {
	h := uintptr(w.ID)
	current, e := windowInfo(windows.HWND(h))
	if e != nil || !current.Matches(w) || !current.SameSize(w) || int64(w.Width)*int64(w.Height) > 40000000 {
		return nil, ErrChanged
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	dc, _, _ := getDC.Call(h)
	if dc == 0 {
		return nil, ErrPermission
	}
	defer releaseDC.Call(h, dc)
	memory, _, _ := createDC.Call(dc)
	if memory == 0 {
		return nil, ErrPermission
	}
	defer deleteDC.Call(memory)
	header := dibHeader{Size: 40, W: int32(w.Width), H: -int32(w.Height), Planes: 1, Bits: 32}
	var start *byte
	bitmap, _, _ := createSection.Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&start)), 0, 0)
	if bitmap == 0 || start == nil {
		return nil, ErrPermission
	}
	defer deleteObject.Call(bitmap)
	original, _, _ := selectObject.Call(memory, bitmap)
	defer selectObject.Call(memory, original)
	// Ask only this window to paint its own client area, with a timeout.
	// Do not fall back to copying the screen behind it.
	var reply uintptr
	if ok, _, _ := printClient.Call(h, 0x0317, memory, 0x1e, 2, 2500, uintptr(unsafe.Pointer(&reply))); ok == 0 {
		return nil, ErrChanged
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	raw := unsafe.Slice(start, 4*w.Width*w.Height)
	canvas := image.NewRGBA(image.Rect(0, 0, w.Width, w.Height))
	for i := 0; i < len(raw); i += 4 {
		canvas.Pix[i], canvas.Pix[i+1], canvas.Pix[i+2], canvas.Pix[i+3] = raw[i+2], raw[i+1], raw[i], 255
	}
	var out bytes.Buffer
	e = jpeg.Encode(&out, canvas, &jpeg.Options{Quality: 87})
	return out.Bytes(), e
}
func (s System) Perform(ctx context.Context, w Window, ev Event) error {
	h := windows.HWND(w.ID)
	current, e := windowInfo(h)
	if e != nil || !current.Matches(w) || !current.SameSize(w) || s.Corner() {
		return ErrChanged
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if windows.GetForegroundWindow() != h {
		activate.Call(uintptr(h))
		for i := 0; i < 20 && windows.GetForegroundWindow() != h && ctx.Err() == nil; i++ {
			time.Sleep(15 * time.Millisecond)
		}
	}
	thread, e := windows.GetWindowThreadProcessId(h, nil)
	if e != nil || windows.GetForegroundWindow() != h {
		return ErrChanged
	}
	send := func(target windows.HWND, event, a, b uintptr) error {
		var pid uint32
		root, _, _ := ancestor.Call(uintptr(target), 2)
		if _, e := windows.GetWindowThreadProcessId(target, &pid); e != nil || int(pid) != w.PID || root != uintptr(h) ||
			windows.GetForegroundWindow() != h ||
			ctx.Err() != nil ||
			s.Corner() {
			return ErrChanged
		}
		if ok, _, _ := message.Call(uintptr(target), event, a, b); ok == 0 {
			return ErrPermission
		}
		return nil
	}
	if ev.Action == "type" || ev.Action == "key" {
		info := windows.GUIThreadInfo{}
		info.Size = uint32(unsafe.Sizeof(info))
		if e = windows.GetGUIThreadInfo(thread, &info); e != nil || info.Focus == 0 {
			return ErrChanged
		}
		if ev.Action == "type" {
			for _, ch := range utf16.Encode([]rune(ev.Text)) {
				if e = send(info.Focus, 0x102, uintptr(ch), 1); e != nil {
					return e
				}
			}
			return nil
		}
		key := map[string]uintptr{"tab": 9, "enter": 13, "space": 32, "escape": 27, "backspace": 8, "left": 37, "up": 38, "right": 39, "down": 40, "home": 36, "end": 35, "pageup": 33, "pagedown": 34}[ev.Key]
		if key == 0 {
			return ErrPermission
		}
		if e = send(info.Focus, 0x100, key, 1); e != nil {
			return e
		}
		return send(info.Focus, 0x101, key, 0xc0000001)
	}
	loc := point{int32(ev.X), int32(ev.Y)}
	if ok, _, _ := toScreen.Call(uintptr(h), uintptr(unsafe.Pointer(&loc))); ok == 0 {
		return ErrChanged
	}
	target, _, _ := pointWindow.Call(uintptr(uint32(loc.X)) | (uintptr(uint32(loc.Y)) << 32))
	pack := func() uintptr { return uintptr(uint16(loc.X)) | uintptr(uint16(loc.Y))<<16 }
	if ev.Action == "scroll" {
		return send(windows.HWND(target), 0x20a, uintptr(uint16(-120*ev.Delta))<<16, pack())
	}
	if ok, _, _ := toClient.Call(target, uintptr(unsafe.Pointer(&loc))); ok == 0 {
		return ErrChanged
	}
	if ev.Action == "move" {
		return send(windows.HWND(target), 0x200, 0, pack())
	}
	down, up, button := uintptr(0x201), uintptr(0x202), uintptr(1)
	if ev.Action == "right_click" {
		down, up, button = 0x204, 0x205, 2
	}
	if e = send(windows.HWND(target), down, button, pack()); e != nil {
		return e
	}
	if e = send(windows.HWND(target), up, 0, pack()); e != nil {
		return e
	}
	if ev.Action == "double_click" {
		if e = send(windows.HWND(target), 0x203, button, pack()); e != nil {
			return e
		}
		return send(windows.HWND(target), up, 0, pack())
	}
	return nil
}
func (System) Corner() bool {
	var loc point
	if ok, _, _ := getCursor.Call(uintptr(unsafe.Pointer(&loc))); ok == 0 {
		return true
	}
	width, _, _ := getScreen.Call(0)
	height, _, _ := getScreen.Call(1)
	return (loc.X <= 3 || loc.X >= int32(width)-4) && (loc.Y <= 3 || loc.Y >= int32(height)-4)
}
