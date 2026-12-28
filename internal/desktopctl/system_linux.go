package desktopctl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func (System) Permissions(request string) Status {
	if os.Getenv("DISPLAY") == "" || os.Getenv("XDG_SESSION_TYPE") == "wayland" || os.Getenv("WAYLAND_DISPLAY") != "" {
		return Status{Reason: "Linux 需要可用的 X11 桌面会话，Wayland 请使用浏览器面板"}
	}
	for _, exe := range []string{"xdotool", "import"} {
		if _, e := exec.LookPath(exe); e != nil {
			return Status{Reason: "请先安装 xdotool 和 ImageMagick 的 import 命令"}
		}
	}
	return Status{Available: true, Screen: true, Input: true}
}

type shortOutput struct {
	bytes.Buffer
	remaining int
}

func (b *shortOutput) Write(p []byte) (int, error) {
	if len(p) > b.remaining {
		return 0, errors.New("窗口信息过大")
	}
	b.remaining -= len(p)
	return b.Buffer.Write(p)
}
func x11(parent context.Context, exe string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = "/"
	for _, key := range []string{"DISPLAY", "LANG", "PATH", "XAUTHORITY", "HOME", "XDG_RUNTIME_DIR"} {
		if value := os.Getenv(key); value != "" {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	data := shortOutput{remaining: 4 << 20}
	if exe == "import" {
		data.remaining = 64 << 20
	}
	cmd.Stdout = &data
	if e := cmd.Run(); e != nil {
		return nil, e
	}
	return data.Bytes(), nil
}
func xdo(ctx context.Context, args ...string) string {
	b, _ := x11(ctx, "xdotool", args...)
	return strings.TrimSpace(string(b))
}
func xMap(value string) map[string]int {
	result := map[string]int{}
	for _, line := range strings.Split(value, "\n") {
		k, v, _ := strings.Cut(line, "=")
		result[k], _ = strconv.Atoi(v)
	}
	return result
}
func xWindow(ctx context.Context, id string) (Window, error) {
	n, e := strconv.ParseInt(id, 10, 64)
	if e != nil || n < 1 {
		return Window{}, ErrChanged
	}
	pid, e := strconv.Atoi(xdo(ctx, "getwindowpid", id))
	if e != nil || pid == os.Getpid() || pid < 1 {
		return Window{}, ErrChanged
	}
	path, e := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if e != nil {
		return Window{}, ErrChanged
	}
	geo := xMap(xdo(ctx, "getwindowgeometry", "--shell", id))
	w := Window{
		ID:     n,
		PID:    pid,
		Name:   filepath.Base(path),
		App:    path,
		Title:  xdo(ctx, "getwindowname", id),
		X:      geo["X"],
		Y:      geo["Y"],
		Width:  geo["WIDTH"],
		Height: geo["HEIGHT"],
	}
	if !w.Valid() {
		return Window{}, ErrChanged
	}
	return w, nil
}
func (s System) Windows(ctx context.Context) ([]Window, error) {
	if !s.Permissions("").Available {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	ids := strings.Fields(xdo(ctx, "search", "--onlyvisible", "--name", "."))
	rows := []Window{}
	for _, id := range ids[:min(len(ids), 128)] {
		if ctx.Err() != nil {
			break
		}
		if w, e := xWindow(ctx, id); e == nil {
			rows = append(rows, w)
		}
	}
	return rows, nil
}
func (System) Capture(ctx context.Context, w Window) ([]byte, error) {
	id := strconv.FormatInt(w.ID, 10)
	before, e := xWindow(ctx, id)
	if e != nil || !before.Matches(w) || !before.SameSize(w) {
		return nil, ErrChanged
	}
	data, e := x11(
		ctx,
		"import",
		"-limit",
		"memory",
		"192MiB",
		"-limit",
		"disk",
		"0",
		"-window",
		id,
		"-resize",
		"1800x1800>",
		"png:-",
	)
	if e != nil {
		return nil, ErrPermission
	}
	after, e := xWindow(ctx, id)
	if e != nil || !after.Matches(w) || !after.SameSize(w) {
		return nil, ErrChanged
	}
	return data, nil
}
func (s System) Perform(ctx context.Context, w Window, ev Event) error {
	id := strconv.FormatInt(w.ID, 10)
	if s.Corner() {
		return ErrPermission
	}
	if _, e := x11(ctx, "xdotool", "windowactivate", "--sync", id); e != nil {
		return ErrChanged
	}
	active, e := xWindow(ctx, xdo(ctx, "getactivewindow"))
	if e != nil || !active.Matches(w) || !active.SameSize(w) || s.Corner() {
		return ErrChanged
	}
	var args []string
	switch ev.Action {
	case "type":
		args = []string{"type", "--window", id, "--clearmodifiers", "--delay", "2", "--", ev.Text}
	case "key":
		name := map[string]string{"enter": "Return", "tab": "Tab", "backspace": "BackSpace", "space": "space", "escape": "Escape", "left": "Left", "right": "Right", "up": "Up", "down": "Down", "home": "Home", "end": "End", "pageup": "Page_Up", "pagedown": "Page_Down"}[ev.Key]
		if name == "" {
			return ErrPermission
		}
		args = []string{"key", "--window", id, "--clearmodifiers", name}
	default:
		args = []string{"mousemove", "--window", id, strconv.Itoa(ev.X), strconv.Itoa(ev.Y)}
		if ev.Action != "move" {
			button, repeat := 1, 1
			switch ev.Action {
			case "double_click":
				repeat = 2
			case "right_click":
				button = 3
			case "scroll":
				button = 5
				repeat = ev.Delta
				if repeat < 0 {
					button = 4
					repeat = -repeat
				}
			case "click":
			default:
				return ErrPermission
			}
			args = append(args, "click", "--window", id, "--repeat", strconv.Itoa(repeat), strconv.Itoa(button))
		}
	}
	_, e = x11(ctx, "xdotool", args...)
	return e
}
func (System) Corner() bool {
	env := xMap(xdo(context.Background(), "getmouselocation", "--shell"))
	screen := strings.Fields(xdo(context.Background(), "getdisplaygeometry"))
	if len(screen) != 2 || len(env) == 0 {
		return true
	}
	w, _ := strconv.Atoi(screen[0])
	h, _ := strconv.Atoi(screen[1])
	return (env["X"] <= 3 || env["X"] >= w-4) && (env["Y"] <= 3 || env["Y"] >= h-4)
}
