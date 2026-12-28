package native

import (
	"archive/zip"
	"bytes"
	assets "embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

//go:embed editor_adapters/*
var editorSources assets.FS

type adapterFile struct{ source, name string }

var editorPackages = map[string][]adapterFile{
	"blender": {{"blender.py", "bqtrain_editor/__init__.py"}},
	"unity":   {{"BQTrainWindow.cs", "Assets/Editor/BQTrainWindow.cs"}},
	"unreal":  {{"unreal.py", "Content/Python/bqtrain_editor.py"}},
	"godot": {
		{"plugin.cfg", "addons/bqtrain/plugin.cfg"},
		{"panel.gd", "addons/bqtrain/panel.gd"},
		{"scene.gd", "addons/bqtrain/scene.gd"},
	},
	"roblox": {{"bqtrain.plugin.lua", "BQTrain.plugin.lua"}},
}

func adapterData(file adapterFile) ([]byte, error) {
	return editorSources.ReadFile("editor_adapters/" + file.source)
}
func (s *Service) downloadEditorAdapter(w http.ResponseWriter, r *http.Request, p string) (any, error) {
	if r.Method != "GET" || location(r.Context()).Remote || s.member != nil || !s.owner() {
		return nil, noAccess
	}
	key := strings.TrimSuffix(strings.TrimPrefix(p, "mcp/servers/builtins/"), "/adapter.zip")
	files := editorPackages[key]
	if len(files) == 0 {
		return nil, noAccess
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, file := range files {
		data, e := adapterData(file)
		if e != nil {
			return nil, e
		}
		item, e := z.Create(file.name)
		if e != nil {
			return nil, e
		}
		if _, e = item.Write(data); e != nil {
			return nil, e
		}
	}
	if e := z.Close(); e != nil {
		return nil, e
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"BQTrain-%s.zip\"", key))
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b.Bytes())
	return nil, sent
}

func adapterProject(root *os.Root, key string) bool {
	switch key {
	case "godot":
		st, e := root.Stat("project.godot")
		return e == nil && st.Mode().IsRegular()
	case "unity":
		st, e := root.Stat("Assets")
		if e != nil || !st.IsDir() {
			return false
		}
		st, e = root.Stat("ProjectSettings")
		return e == nil && st.IsDir()
	case "unreal":
		files, e := fs.Glob(root.FS(), "*.uproject")
		return e == nil && len(files) > 0
	}
	return false
}

// Install only the embedded adapter files, never edit a user's startup
// script or overwrite existing code. On failure remove only our new files.
func installAdapter(path, key string) ([]string, error) {
	if !filepath.IsAbs(path) || !slices.Contains([]string{"unity", "godot", "unreal"}, key) {
		return nil, noAccess
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if !adapterProject(root, key) {
		return nil, errors.New("请先选择对应的编辑器项目根目录")
	}
	written := []string{}
	names := []string{}
	success := false
	defer func() {
		if !success {
			for _, name := range written {
				root.Remove(name)
			}
		}
	}()
	for _, file := range editorPackages[key] {
		name := filepath.FromSlash(file.name)
		names = append(names, file.name)
		data, e := adapterData(file)
		if e != nil {
			return nil, e
		}
		parent := "."
		for _, part := range strings.Split(filepath.Dir(name), string(filepath.Separator)) {
			parent = filepath.Join(parent, part)
			if e = root.Mkdir(parent, 0755); e != nil && !errors.Is(e, fs.ErrExist) {
				return nil, e
			}
			st, err := root.Lstat(parent)
			if err != nil || !st.IsDir() {
				return nil, errors.New("扩展目录不是普通文件夹")
			}
		}
		f, e := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
		if errors.Is(e, fs.ErrExist) {
			if st, e := root.Lstat(name); e == nil && st.Mode().IsRegular() && st.Size() == int64(len(data)) {
				if current, e := root.ReadFile(name); e == nil && bytes.Equal(current, data) {
					continue
				}
			}
			return nil, fmt.Errorf("已有同名文件 %s，未覆盖。请手动检查已有扩展", file.name)
		}
		if e != nil {
			return nil, e
		}
		written = append(written, name)
		_, e = f.Write(data)
		closeErr := f.Close()
		if e != nil {
			return nil, e
		}
		if closeErr != nil {
			return nil, closeErr
		}
	}
	success = true
	return names, nil
}
func (s *Service) installEditor(r *http.Request, info editorInfo, op string, m M) (M, error) {
	if r.Method != "POST" || !s.cfg.Tools || !s.owner() || s.member != nil || location(r.Context()).Remote ||
		m["consent"] != true {
		return nil, noAccess
	}
	if op == "launch" {
		if info.key != "blender" {
			return nil, noAccess
		}
		if str(m, "blender_path") == "" {
			m["blender_path"] = blenderBinary()
		}
		cfg, e := buildEditorConfig(info, nil, m)
		if e != nil {
			return nil, e
		}
		exe := str(cfg, "blender_path")
		if exe == "" {
			return nil, errors.New("请先选择 Blender 程序")
		}
		cmd := exec.Command(exe, "--disable-autoexec")
		cmd.Dir = filepath.Dir(exe)
		if e = cmd.Start(); e != nil {
			return nil, errors.New("无法启动 Blender，请检查程序和权限")
		}
		go func() { _ = cmd.Wait() }()
		return M{"started": true}, nil
	}
	path, e := editorProject(str(m, "project_path"))
	if e != nil {
		return nil, e
	}
	names, e := installAdapter(path, info.key)
	return M{"files": names}, e
}
