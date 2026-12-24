package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"bqtrain/internal/studio"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) Confirm(message, title string) (bool, error) {
	b, err := wails.MessageDialog(a.ctx, wails.MessageDialogOptions{Type: wails.QuestionDialog, Title: title, Message: message, Buttons: []string{"继续", "取消"}, DefaultButton: "取消", CancelButton: "取消"})
	return b == "继续" || b == "Yes" || b == "OK", err
}
func (a *App) Pick(kind, title string) (string, error) {
	opts := wails.OpenDialogOptions{Title: title, ShowHiddenFiles: true, CanCreateDirectories: true}
	switch kind {
	case "file":
		return wails.OpenFileDialog(a.ctx, opts)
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
	home := a.state.Home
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
	return wails.SaveFileDialog(a.ctx, wails.SaveDialogOptions{Title: "另存为", DefaultFilename: name, CanCreateDirectories: true})
}
func (a *App) SaveText(name, text string) (bool, error) {
	path, err := a.saveAs(name)
	if err != nil || path == "" {
		return false, err
	}
	err = studio.WritePrivate(path, []byte(text))
	return err == nil, err
}
func (a *App) Download(path, name, body string) (bool, error) {
	c, err := a.connected()
	if err != nil {
		return false, err
	}
	if !studio.ValidPath(path) {
		return false, errors.New("无效的下载路径")
	}
	dest, err := a.saveAs(name)
	if err != nil || dest == "" {
		return false, err
	}
	method := "GET"
	if body != "" {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(a.ctx, method, path, strings.NewReader(body))
	if err != nil {
		return false, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.Do(req)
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

// PickFolderGrant never accepts a renderer-provided path. The native picker
// must be displayed for each folder linked to this instance.
func (a *App) PickFolderGrant() (string, error) {
	a.mu.Lock()
	p := a.proc
	local := a.local
	running := a.state.Phase == "running"
	a.mu.Unlock()
	if running && p == nil && local != nil {
		if _, err := local.ensure(a.ctx); err != nil {
			return "", err
		}
		a.mu.Lock()
		p = a.proc
		a.mu.Unlock()
	}
	if !running || p == nil {
		return "", errors.New("仅可关联本地服务上的目录")
	}
	path, err := wails.OpenDirectoryDialog(a.ctx, wails.OpenDialogOptions{Title: "允许 Studio 关联此文件夹中的文件"})
	if err != nil || path == "" {
		return "", err
	}
	return p.FolderGrant(path)
}
