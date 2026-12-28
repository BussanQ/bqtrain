package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"bqtrain/internal/hostenv"
)

// This preference is separate from both workspaces. Explicit launch flags
// and BQTRAIN_HOME always take priority. No server route can modify it.
type DesktopWorkspace struct {
	Active    string `json:"active"`
	Default   string `json:"default"`
	Next      string `json:"next"`
	Managed   bool   `json:"managed"`
	Warning   string `json:"warning"`
	LoginItem bool   `json:"loginItem"`
}

func desktopWorkspaceFile() (string, error) {
	base, e := os.UserConfigDir()
	if e != nil || !filepath.IsAbs(base) {
		return "", errors.New("无法获取桌面配置目录")
	}
	return filepath.Join(base, "BQTrain", "workspace.json"), nil
}

func containsPath(parent, name string) bool {
	rel, e := filepath.Rel(parent, name)
	return e == nil && (rel == "." || filepath.IsLocal(rel))
}
func workspaceCandidate(name string) (string, error) {
	if !filepath.IsAbs(name) || strings.ContainsAny(name, "\r\n\x00") || len(name) > 4096 {
		return "", errors.New("请选择本机工作区的绝对路径")
	}
	resolved, e := filepath.EvalSymlinks(name)
	if e != nil {
		return "", errors.New("所选工作区已移动或无法访问")
	}
	if e = hostenv.ValidateWorkspacePath(name); e != nil {
		return "", errors.New("请选择专用的 BQTrain 目录，不能使用系统根目录、个人主目录或其他应用的工作区")
	}
	dir, e := os.OpenRoot(resolved)
	if e != nil {
		return "", errors.New("所选工作区已移动或无法访问")
	}
	defer dir.Close()
	for _, pair := range [][2]string{{"workspace", "bqtrain.db"}, {"studio", "studio.db"}} {
		if sub, e := dir.Lstat(pair[0]); e == nil && sub.IsDir() {
			if st, e := dir.Lstat(filepath.Join(pair[0], pair[1])); e == nil && st.Mode().IsRegular() {
				return resolved, nil
			}
		}
	}
	f, e := dir.Open(".")
	if e != nil {
		return "", e
	}
	defer f.Close()
	for {
		names, err := f.Readdirnames(32)
		for _, name := range names {
			switch name {
			case ".DS_Store", "desktop.ini", "Thumbs.db", ".workbench.lock":
			default:
				return "", errors.New("请选择空目录或已有的 BQTrain 工作区。不会合并或移动其他文件")
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return resolved, nil
}

func desktopWorkspaceChoice(fallback string) (DesktopWorkspace, error) {
	v := DesktopWorkspace{Active: fallback, Default: fallback, Next: fallback, Managed: os.Getenv("BQTRAIN_HOME") != ""}
	home, e := os.UserHomeDir()
	if e == nil {
		v.Default = filepath.Join(home, ".bqtrain")
	}
	if v.Managed {
		return v, nil
	}
	file, e := desktopWorkspaceFile()
	if e != nil {
		return v, e
	}
	st, e := os.Lstat(file)
	if os.IsNotExist(e) {
		return v, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() > 32768 {
		return v, errors.New("桌面工作区位置记录不可读，请重新选择")
	}
	raw, e := os.ReadFile(file)
	var data struct {
		Home string `json:"home"`
	}
	if e != nil || json.Unmarshal(raw, &data) != nil {
		return v, errors.New("桌面工作区位置记录不可读，请重新选择")
	}
	if data.Home == "" {
		return v, nil
	}
	v.Next = data.Home
	path, e := workspaceCandidate(data.Home)
	if e != nil {
		return v, e
	}
	if path != data.Home {
		return v, errors.New("目标工作区路径已变化，请重新选择")
	}
	return v, nil
}

func saveDesktopWorkspace(next string) error {
	if os.Getenv("BQTRAIN_HOME") != "" {
		return errors.New("工作区位置由启动参数或 BQTRAIN_HOME 指定")
	}
	file, e := desktopWorkspaceFile()
	if e != nil {
		return e
	}
	if next != "" {
		resolved, e := workspaceCandidate(next)
		if e != nil {
			return e
		}
		next = resolved
		if containsPath(next, file) {
			return errors.New("工作区不能包含桌面位置记录目录")
		}
	}
	if e = os.MkdirAll(filepath.Dir(file), 0700); e != nil {
		return e
	}
	raw, e := json.Marshal(map[string]string{"home": next})
	if e != nil {
		return e
	}
	return hostenv.WritePrivate(file, raw)
}

func (a *App) WorkspaceLocation() DesktopWorkspace {
	a.mu.Lock()
	active := a.state.Home
	a.mu.Unlock()
	base, e := hostenv.Root()
	if e != nil {
		return DesktopWorkspace{Active: active, Warning: e.Error()}
	}
	v, e := desktopWorkspaceChoice(base)
	v.Active = active
	if e != nil {
		v.Warning = e.Error()
	}
	a.desktop.Lock()
	v.LoginItem = a.desktop.saved.Login
	a.desktop.Unlock()
	return v
}

func (a *App) ChooseWorkspaceLocation(reset bool) (DesktopWorkspace, error) {
	if !a.workspacePicker.TryLock() {
		return DesktopWorkspace{}, errors.New("正在选择工作区")
	}
	defer a.workspacePicker.Unlock()
	current := a.WorkspaceLocation()
	if current.Managed {
		return current, errors.New("工作区位置由启动参数或 BQTRAIN_HOME 指定")
	}
	candidate := current.Default
	if !reset {
		name, e := a.Pick("directory", a.label("选择空目录或可信的 BQTrain 工作区"))
		if e != nil || name == "" {
			return current, e
		}
		candidate, e = workspaceCandidate(name)
		if e != nil {
			return current, e
		}
	}
	if candidate == current.Next && current.Warning == "" {
		return current, nil
	}
	warning := a.label("下次正常打开桌面应用时将使用此目录。不会复制或删除原文件。已有工作区可能自动运行任务，请确认该位置可信。")
	if current.LoginItem {
		warning += "\n" + a.label("现有登录启动项仍指向原工作区。")
	}
	ok, e := a.Confirm(warning+"\n\n"+candidate, a.label("切换工作区位置？"))
	if e != nil || !ok {
		return current, e
	}
	if reset {
		candidate = ""
	}
	if e = saveDesktopWorkspace(candidate); e != nil {
		return current, e
	}
	return a.WorkspaceLocation(), nil
}
