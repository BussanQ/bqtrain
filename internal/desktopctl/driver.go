// Package desktopctl exposes a single user-selected application window. It
// never reads the system clipboard or takes whole-desktop screenshots.
package desktopctl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/image/draw"
)

type Window struct {
	ID     int64  `json:"id"`
	PID    int    `json:"pid"`
	App    string `json:"app"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}
type Status struct {
	Available bool   `json:"available"`
	Screen    bool   `json:"screen"`
	Input     bool   `json:"input"`
	Reason    string `json:"reason"`
}
type Event struct {
	Action string `json:"action"`
	Text   string `json:"text"`
	Key    string `json:"key"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Delta  int    `json:"delta"`
}
type Driver interface {
	Permissions(string) Status
	Windows(context.Context) ([]Window, error)
	Capture(context.Context, Window) ([]byte, error)
	Perform(context.Context, Window, Event) error
	Corner() bool
}

type System struct{}

var ErrChanged = errors.New("目标窗口已变化、不可见或失去焦点，请重新选择")
var ErrPermission = errors.New("电脑操作未获得本机授权")
var ErrUnsupported = errors.New("当前桌面环境不支持窗口控制")
var ErrPosition = errors.New("坐标不在授权窗口内，请重新截图确认")

func (w Window) Valid() bool {
	return w.ID > 0 && w.PID > 0 && w.App != "" && w.Name != "" && w.Width >= 64 && w.Height >= 48 && w.Width <= 16384 &&
		w.Height <= 16384
}
func (w Window) Matches(v Window) bool {
	return w.Valid() && v.Valid() && w.ID == v.ID && w.PID == v.PID && w.App == v.App
}
func (w Window) SameSize(v Window) bool { return w.Width == v.Width && w.Height == v.Height }

func (w Window) Scale(event Event, width, height int) (Event, error) {
	switch event.Action {
	case "type":
		if strings.TrimSpace(event.Text) == "" || utf8.RuneCountInString(event.Text) > 1000 ||
			strings.IndexFunc(event.Text, unicode.IsControl) >= 0 {
			return Event{}, errors.New("请输入 1 到 1000 个可见字符，换行请单独确认")
		}
	case "key":
		switch event.Key {
		case "enter",
			"tab",
			"escape",
			"space",
			"backspace",
			"left",
			"right",
			"up",
			"down",
			"home",
			"end",
			"pageup",
			"pagedown":
		default:
			return Event{}, ErrPermission
		}
	case "click", "double_click", "right_click", "move", "scroll":
		if width < 1 || height < 1 || event.X < 0 || event.Y < 0 || event.X >= width || event.Y >= height || !w.Valid() {
			return Event{}, ErrPosition
		}
		if event.Action == "scroll" && (event.Delta == 0 || event.Delta > 10 || event.Delta < -10) {
			return Event{}, ErrPosition
		}
		event.X = min(w.Width-1, int((float64(event.X)+.5)*float64(w.Width)/float64(width)))
		event.Y = min(w.Height-1, int((float64(event.Y)+.5)*float64(w.Height)/float64(height)))
	default:
		return Event{}, ErrPermission
	}
	return event, nil
}

// All coordinators see the same bounded image dimensions, independent of
// Retina/HiDPI scale. A subsequent pointer event must use this exact frame.
func Frame(data []byte) ([]byte, int, int, error) {
	if len(data) > 64<<20 || len(data) == 0 {
		return nil, 0, 0, ErrPermission
	}
	conf, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || conf.Width < 1 || conf.Height < 1 || int64(conf.Width)*int64(conf.Height) > 40000000 {
		return nil, 0, 0, errors.New("截取的窗口图像无效或过大")
	}
	src, _, e := image.Decode(bytes.NewReader(data))
	if e != nil {
		return nil, 0, 0, e
	}
	scale := math.Min(1, 1440/float64(max(conf.Width, conf.Height)))
	width, height := max(1, int(float64(conf.Width)*scale)), max(1, int(float64(conf.Height)*scale))
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.ApproxBiLinear.Scale(canvas, canvas.Bounds(), src, src.Bounds(), draw.Src, nil)
	var output bytes.Buffer
	if e = jpeg.Encode(&output, canvas, &jpeg.Options{Quality: 81}); e != nil {
		return nil, 0, 0, e
	}
	if output.Len() > 3<<20 {
		return nil, 0, 0, fmt.Errorf("窗口图像超过 3 MiB")
	}
	return output.Bytes(), width, height, nil
}
