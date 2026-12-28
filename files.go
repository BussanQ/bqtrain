package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"

	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) Confirm(message, title string) (bool, error) {
	accept, cancel := a.label("继续"), a.label("取消")
	b, err := wails.MessageDialog(
		a.ctx,
		wails.MessageDialogOptions{
			Type:          wails.QuestionDialog,
			Title:         title,
			Message:       message,
			Buttons:       []string{accept, cancel},
			DefaultButton: cancel,
			CancelButton:  cancel,
		},
	)
	return b == accept || b == "Yes" || strings.EqualFold(b, "OK"), err
}
func (a *App) Pick(kind, title string) (string, error) {
	opts := wails.OpenDialogOptions{Title: title, ShowHiddenFiles: true, CanCreateDirectories: true}
	switch kind {
	case "file":
		return wails.OpenFileDialog(a.ctx, opts)
	case "dataset":
		// Grant by picker purpose and exact file identity, independent of UI copy.
		opts.Title = a.label("选择数据集")
		a.mu.Lock()
		local := a.local
		a.mu.Unlock()
		path, err := wails.OpenFileDialog(a.ctx, opts)
		if err == nil && path != "" && local != nil && local.native.OwnerActive() {
			local.native.AllowDatasetFile(path)
		}
		return path, err
	case "directory":
		return wails.OpenDirectoryDialog(a.ctx, opts)
	case "save":
		return wails.SaveFileDialog(a.ctx, wails.SaveDialogOptions{Title: title, CanCreateDirectories: true})
	}
	return "", errors.New("未识别的文件选择类型")
}
func (a *App) External(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return errors.New("无效的网页链接")
	}
	wails.BrowserOpenURL(a.ctx, u.String())
	return nil
}
func (a *App) OpenHome() error {
	a.mu.Lock()
	home := a.state.Home
	a.mu.Unlock()
	return openDirectory(home)
}
func (a *App) OpenLogFolder() error {
	a.mu.Lock()
	home := a.state.Home
	a.mu.Unlock()
	dir := filepath.Join(home, "runtime-logs")
	if info, e := os.Lstat(dir); e != nil || !info.IsDir() {
		return errors.New("日志目录不可用")
	}
	return openDirectory(dir)
}
func openDirectory(home string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("/usr/bin/open", home).Run()
	case "windows":
		return exec.Command("explorer", home).Run()
	default:
		return exec.Command("xdg-open", home).Run()
	}
}

func (a *App) saveAs(name string) (string, error) {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	if name == "" || name == "." || name == ".." || name == "/" {
		name = "download"
	}
	return wails.SaveFileDialog(
		a.ctx,
		wails.SaveDialogOptions{Title: a.label("另存为"), DefaultFilename: name, CanCreateDirectories: true},
	)
}

// SavePNG accepts only a bounded canvas export and always uses a native
// save dialog. The browser client keeps the same bytes entirely in the tab.
func (a *App) SavePNG(name, data string) (bool, error) {
	raw, e := validateCanvasPNG(data)
	if e != nil {
		return false, e
	}
	path, e := a.saveAs(strings.TrimSuffix(name, ".png") + ".png")
	if e != nil || path == "" {
		return false, e
	}
	e = hostenv.WritePrivate(path, raw)
	return e == nil, e
}
func (a *App) CopyPNG(data string) error {
	raw, e := validateCanvasPNG(data)
	if e != nil {
		return e
	}
	return copyImagePNG(raw)
}

var imageClipboardUnavailable = errors.New("无法写入图片剪贴板，请使用下载")

func validateCanvasPNG(data string) ([]byte, error) {
	if len(data) > 64<<20 {
		return nil, errors.New("图片超过保存上限")
	}
	raw, e := base64.StdEncoding.DecodeString(data)
	if e != nil {
		return nil, e
	}
	conf, e := png.DecodeConfig(bytes.NewReader(raw))
	if e != nil || int64(conf.Width)*int64(conf.Height) > 40000000 {
		return nil, errors.New("PNG 图片无效或过大")
	}
	if _, e = png.Decode(bytes.NewReader(raw)); e != nil {
		return nil, errors.New("PNG 图片无效或过大")
	}
	return raw, nil
}
func (a *App) SaveText(name, text string) (bool, error) {
	path, err := a.saveAs(name)
	if err != nil || path == "" {
		return false, err
	}
	err = hostenv.WritePrivate(path, []byte(text))
	return err == nil, err
}
func (a *App) Download(path, name, body string) (bool, error) {
	if !gateway.ValidPath(path) {
		return false, errors.New("无效的下载路径")
	}
	a.mu.Lock()
	gate, running := a.gate, a.state.Phase == "running"
	a.mu.Unlock()
	if gate == nil || !running {
		return false, errors.New("工作区未连接")
	}
	dest, err := a.saveAs(name)
	if err != nil || dest == "" {
		return false, err
	}
	a.mu.Lock()
	changed := a.gate != gate || a.state.Phase != "running"
	a.mu.Unlock()
	if changed {
		return false, errors.New("工作区已切换，请重新下载")
	}
	res, err := gate.Download(a.ctx, path, body)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return false, fmt.Errorf("下载失败（HTTP %d）", res.StatusCode)
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".bqtrain-download-")
	if err != nil {
		return false, err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, res.Body)
	e := f.Close()
	if err != nil {
		return false, err
	}
	if e != nil {
		return false, e
	}
	err = os.Rename(f.Name(), dest)
	return err == nil, err
}

// Authorize the exact folder chosen for this desktop session. An HTTP request
// alone must not be able to bind a project to an arbitrary path on the host.
func (a *App) PickWorkspaceFolder() (string, error) {
	a.mu.Lock()
	l := a.local
	a.mu.Unlock()
	if l == nil || !l.native.OwnerActive() {
		return "", errWorkspaceOwner
	}
	path, err := wails.OpenDirectoryDialog(a.ctx, wails.OpenDialogOptions{Title: a.label("允许 BQTrain 关联此文件夹中的文件")})
	if err != nil || path == "" {
		return "", err
	}
	return l.native.GrantFolder(path)
}

// WorkspaceFile accepts identifiers and a workspace-relative path. A request
// cannot select an application, provide command-line flags or open arbitrary
// host paths. Server users download the file instead.
func (a *App) WorkspaceFile(action, thread, project, name string) (string, error) {
	a.mu.Lock()
	l := a.local
	a.mu.Unlock()
	if l == nil || l.native == nil || !l.native.OwnerActive() {
		return "", errWorkspaceOwner
	}
	var copied string
	err := l.native.WithWorkspaceFile(thread, project, name, func(path string, info os.FileInfo) error {
		if action == "path" {
			copied = path
			return nil
		}
		if action == "open" && !openableWorkspaceFile(path, info.Mode()) {
			return errors.New("此文件类型不能直接打开，请先另存为")
		}
		if action != "open" && action != "reveal" {
			return errors.New("未知的文件操作")
		}
		cmd := workspaceFileCommand(runtime.GOOS, path, action == "reveal")
		if e := cmd.Start(); e != nil {
			return e
		}
		go func() { _ = cmd.Wait() }()
		return nil
	})
	return copied, err
}

func openableWorkspaceFile(path string, mode os.FileMode) bool {
	if !mode.IsRegular() || mode.Perm()&0111 != 0 {
		return false
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt",
		".md",
		".log",
		".json",
		".jsonl",
		".pdf",
		".png",
		".jpg",
		".jpeg",
		".gif",
		".webp",
		".bmp",
		".avif",
		".wav",
		".mp3",
		".m4a",
		".flac",
		".mp4",
		".mov",
		".webm":
		return true
	}
	return false
}
func workspaceFileCommand(platform, path string, reveal bool) *exec.Cmd {
	switch platform {
	case "darwin":
		if reveal {
			return exec.Command("/usr/bin/open", "-R", path)
		}
		return exec.Command("/usr/bin/open", path)
	case "windows":
		if reveal {
			return exec.Command("explorer.exe", "/select,", path)
		}
		return exec.Command("explorer.exe", path)
	default:
		if reveal {
			path = filepath.Dir(path)
		}
		return exec.Command("xdg-open", path)
	}
}
