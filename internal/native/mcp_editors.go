package native

import (
	"context"

	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

type editorInfo struct {
	key, name, mode, hint, guide string
	port                         int
}

var editorCatalog = []editorInfo{
	{
		"blender",
		"Blender",
		"bridge",
		"安装 BQTrain 扩展后，在 3D 视图侧栏配对。也可连接已有的 HTTP MCP 服务。",
		"https://docs.blender.org/manual/en/latest/editors/preferences/addons.html",
		9876,
	},
	{
		"unity",
		"Unity",
		"mcp",
		"在 Unity 中启用 MCP for Unity 的 HTTP 服务，或者使用 BQTrain 场景扩展。",
		"https://github.com/CoplayDev/unity-mcp",
		8080,
	},
	{
		"godot",
		"Godot",
		"bridge",
		"在 Godot 4 项目中启用 BQTrain 插件，或指定本机 HTTP MCP 服务端口。",
		"https://docs.godotengine.org/en/stable/tutorials/plugins/editor/installing_plugins.html",
		9080,
	},
	{
		"unreal",
		"Unreal Engine",
		"mcp",
		"在编辑器启用 MCP，选择包含 .uproject 的项目目录以读取此项目的访问令牌。也可以选择 BQTrain 场景扩展。",
		"https://dev.epicgames.com/documentation/en-us/unreal-engine",
		8000,
	},
	{
		"figma",
		"Figma",
		"mcp",
		"打开桌面客户端中的设计文件，在开发模式下启用桌面 MCP 服务器。",
		"https://developers.figma.com/docs/figma-mcp-server/local-server-installation/",
		3845,
	},
	{
		"roblox",
		"Roblox Studio",
		"mcp",
		"在应用的助手设置中启用 MCP，本机连接使用官方 StudioMCP。",
		"https://create.roblox.com/docs/studio/mcp",
		0,
	},
}

func builtinEditor(key string) editorInfo {
	for _, item := range editorCatalog {
		if item.key == key {
			return item
		}
	}
	return editorInfo{}
}
func builtinByName(db reader, key string) (M, error) {
	items, e := rows(
		db,
		"SELECT config AS editor_json FROM bq_connectors WHERE json_extract(config,'$.builtin_id')=?",
		key,
	)
	if e != nil {
		return nil, e
	}
	if len(items) == 0 {
		return M{}, nil
	}
	return obj(items[0]["editor"]), nil
}
func blenderBinary() string {
	paths := []string{"/Applications/Blender.app/Contents/MacOS/Blender"}
	if runtime.GOOS == "windows" {
		if root := os.Getenv("ProgramFiles"); filepath.IsAbs(root) {
			matches, _ := filepath.Glob(join(root, "Blender Foundation", "Blender *", "blender.exe"))
			slices.Sort(matches)
			slices.Reverse(matches)
			paths = matches
		}
	}
	if p, e := exec.LookPath("blender"); e == nil {
		paths = append(paths, p)
	}
	for _, p := range paths {
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() && filepath.IsAbs(p) {
			return p
		}
	}
	return ""
}

func robloxSpec() (string, []any, error) {
	const mac = "/Applications/RobloxStudio.app/Contents/MacOS/StudioMCP"
	switch runtime.GOOS {
	case "darwin":
		if st, e := os.Stat(mac); e == nil && st.Mode().IsRegular() {
			return mac, []any{}, nil
		}
	case "windows":
		script := join(os.Getenv("LOCALAPPDATA"), "Roblox", "mcp.bat")
		cmd := join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
		if st, e := os.Stat(script); e == nil && st.Mode().IsRegular() && filepath.IsAbs(script) && filepath.IsAbs(cmd) &&
			!strings.ContainsAny(script, "&%|<>^!\n\r\"") {
			return cmd, []any{"/d", "/c", script}, nil
		}
	}
	return "", nil, errors.New("没有找到 Roblox Studio 的 MCP 程序，请安装并启用本机服务")
}
func editorProject(path string) (string, error) {
	if strings.EqualFold(filepath.Ext(path), ".uproject") {
		path = filepath.Dir(path)
	}
	if path == "" {
		return "", nil
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("请选择本机项目的绝对路径")
	}
	actual, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", errors.New("找不到项目目录")
	}
	st, e := os.Stat(actual)
	if e != nil || !st.IsDir() {
		return "", errors.New("请选择有效的项目目录")
	}
	return actual, nil
}
func engineWireToken(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("请选择包含 .uproject 的 Unreal 项目")
	}
	root, e := os.OpenRoot(path)
	if e != nil {
		return "", errors.New("无法读取当前 Unreal 项目")
	}
	defer root.Close()
	matches, e := fs.Glob(root.FS(), "*.uproject")
	if e != nil || len(matches) == 0 {
		return "", errors.New("指定文件夹中没有 .uproject 文件")
	}
	name := join("Saved", "MCP", "capability-token")
	info, e := root.Lstat(name)
	if e != nil || !info.Mode().IsRegular() {
		return "", errors.New("未发现 Saved/MCP/capability-token，请启动项目并启用 MCP")
	}
	f, e := root.Open(name)
	if e != nil {
		return "", invalidCredential
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(info, st) || !st.Mode().IsRegular() {
		return "", invalidCredential
	}
	data, e := io.ReadAll(io.LimitReader(f, 8193))
	token := strings.TrimSpace(string(data))
	if e != nil || len(data) > 8192 || !validOAuthValue(token) || token == "" {
		return "", invalidCredential
	}
	return token, nil
}

func editorHeaders(cfg M) (M, error) {
	h := M{}
	if cfg["editor_mode"] != "mcp" {
		return h, nil
	}
	switch cfg["builtin_id"] {
	case "unreal":
		token, e := engineWireToken(str(cfg, "project_path"))
		if e != nil {
			return nil, e
		}
		h["X-MCP-Capability-Token"] = token
	case "roblox":
		program, args, e := robloxSpec()
		if e != nil {
			return nil, e
		}
		spec, e := parseStdio(str(cfg, "url"))
		if e != nil || spec["command"] != program || encode(spec["arguments"]) != encode(args) {
			return nil, noAccess
		}
		for _, key := range []string{"LOCALAPPDATA", "APPDATA", "SystemRoot", "USERPROFILE", "HOME"} {
			if p := os.Getenv(key); filepath.IsAbs(p) {
				h[key] = p
			}
		}
	}
	return h, nil
}
func (s *Service) builtinRows(detect bool) ([]M, error) {
	out := []M{}
	for _, info := range editorCatalog {
		cfg, e := builtinByName(s.db, info.key)
		if e != nil {
			return nil, e
		}
		mode, port := str(cfg, "editor_mode"), num(cfg, "port")
		if mode == "" {
			mode = info.mode
		}
		if port == 0 {
			port = info.port
		}
		row := M{
			"builtin_id":   info.key,
			"display_name": info.name,
			"hint":         info.hint,
			"docs_url":     info.guide,
			"port":         port,
			"available":    true,
			"server_id":    cfg["id"],
			"is_enabled":   cfg["is_enabled"] == true,
			"updated_at":   cfg["updated_at"],
			"project_path": cfg["project_path"],
			"blender_path": cfg["blender_path"],
			"editor_mode":  mode,
			"has_bridge":   info.key != "figma",
			"mcp_path":     cfg["mcp_path"],
		}
		if locationUnsupported(info.key) && mode == "mcp" {
			row["available"], row["unavailable_reason"] = false, "此编辑器的桌面 MCP 服务需要 macOS 或 Windows"
		}
		if detect {
			if info.key == "blender" && str(row, "blender_path") == "" {
				row["blender_path"] = blenderBinary()
			}
			if info.key == "roblox" && mode == "mcp" {
				if _, _, e := robloxSpec(); e != nil {
					row["available"], row["unavailable_reason"] = false, e.Error()
				}
			}
		}
		out = append(out, row)
	}
	return out, nil
}
func locationUnsupported(key string) bool {
	return (key == "figma" || key == "roblox") && runtime.GOOS != "darwin" && runtime.GOOS != "windows"
}

func buildEditorConfig(info editorInfo, old, m M) (M, error) {
	mode := str(m, "editor_mode")
	if mode == "" {
		mode = info.mode
	}
	if mode != "mcp" && mode != "bridge" || mode == "bridge" && info.key == "figma" {
		return nil, noAccess
	}
	if mode == "mcp" && locationUnsupported(info.key) {
		return nil, errors.New("此连接模式只支持 macOS 和 Windows")
	}
	port := info.port
	if info.port > 0 && m["port"] != nil {
		if visualRange(m, "port", 1024, 65535, true) != nil {
			return nil, errors.New("端口需在 1024 至 65535 之间")
		}
		port = num(m, "port")
	}
	project, e := editorProject(str(m, "project_path"))
	if e != nil {
		return nil, e
	}
	binary := ""
	if info.key == "blender" {
		binary = str(m, "blender_path")
		if binary != "" {
			if strings.HasSuffix(binary, ".app") {
				binary = join(binary, "Contents", "MacOS", "Blender")
			}
			st, e := os.Stat(binary)
			if !filepath.IsAbs(binary) || e != nil || !st.Mode().IsRegular() ||
				!strings.EqualFold(strings.TrimSuffix(filepath.Base(binary), ".exe"), "blender") {
				return nil, errors.New("请检查 Blender 可执行文件")
			}
		}
	}
	id := str(old, "id")
	if id == "" {
		id = "bqm-" + randomID()
	}
	cfg := M{
		"id":               id,
		"builtin_id":       info.key,
		"display_name":     info.name,
		"is_enabled":       m["is_enabled"] == true,
		"editor_mode":      mode,
		"port":             port,
		"project_path":     project,
		"blender_path":     binary,
		"tools":            []any{},
		"updated_at":       randomID(),
		"disabled_tools":   []any{},
		"tool_permissions": M{},
		"headers":          M{},
	}
	if mode == "bridge" {
		cfg["url"] = "editor://" + info.key
		cfg["tools"] = sceneTools(info.key)
	} else if info.key == "roblox" {
		prog, args, e := robloxSpec()
		if e != nil {
			return nil, e
		}
		cfg["url"] = stdioPrefix + base64.RawURLEncoding.EncodeToString([]byte(encode(M{"command": prog, "arguments": args})))
		cfg["program"] = prog
	} else {
		path := str(m, "mcp_path")
		if path == "" {
			path = "/mcp"
		}
		if path != "/mcp" && path != "/" {
			return nil, invalidServer
		}
		cfg["mcp_path"] = path
		cfg["url"] = fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	}
	if old["url"] == cfg["url"] && old["project_path"] == project && old["blender_path"] == binary {
		for _, key := range []string{"tools", "allowed_tools", "disabled_tools", "tool_permissions"} {
			if old[key] != nil {
				cfg[key] = old[key]
			}
		}
	}
	return cfg, nil
}

func (s *Service) editorRoute(r *http.Request, path string, m M) (any, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	if path == "builtins" && r.Method == "GET" {
		return s.builtinRows(r.URL.Query().Get("detect") != "false")
	}
	key, op, _ := strings.Cut(strings.TrimPrefix(path, "builtins/"), "/")
	info := builtinEditor(key)
	if info.key == "" {
		return nil, noAccess
	}
	if strings.HasPrefix(op, "preview") {
		return s.editorPreview(r, info, op, m)
	}
	if op == "install" || op == "launch" {
		return s.installEditor(r, info, op, m)
	}
	probe := op == "test" && r.Method == "POST"
	if !probe && (op != "" || r.Method != "PUT") {
		return nil, noAccess
	}
	if (probe || m["is_enabled"] == true) && (!s.cfg.Tools || m["consent"] != true) {
		return nil, errors.New("请先授权 BQTrain 访问此编辑器")
	}
	old, e := builtinByName(s.db, key)
	if e != nil {
		return nil, e
	}
	if old["id"] != nil && str(m, "if_updated_at") != str(old, "updated_at") {
		return nil, errors.New("编辑器配置已变更，请刷新")
	}
	var cfg M
	if !probe && m["is_enabled"] == false && old["id"] != nil && m["editor_mode"] == nil {
		cfg = maps.Clone(old)
		cfg["is_enabled"], cfg["updated_at"] = false, randomID()
	} else {
		cfg, e = buildEditorConfig(info, old, m)
		if e != nil {
			return nil, e
		}
	}
	if probe {
		ctx, release := s.agentContext(r.Context(), str(cfg, "id"))
		defer release()
		ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		tools, verified, e := s.editorDiscover(ctx, cfg, true)
		if e != nil {
			return M{"ok": false, "error": e.Error()}, nil
		}
		return M{"ok": true, "tool_count": len(tools), "verified": verified}, nil
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	current, e := builtinByName(tx, key)
	if e != nil || current["updated_at"] != old["updated_at"] {
		return nil, noAccess
	}
	id := str(cfg, "id")
	if _, e = tx.Exec("INSERT OR REPLACE INTO bq_connectors VALUES(?,?)", id, encode(cfg)); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke(id)
	return publicConnector(cfg), nil
}
func (s *Service) editorDiscover(ctx context.Context, cfg M, probe bool) ([]any, bool, error) {
	if cfg["editor_mode"] == "bridge" {
		if probe && !s.editorConnected(str(cfg, "id")) {
			return nil, false, errors.New("请先启用此连接，再打开预览并在编辑器内配对")
		}
		return sceneTools(str(cfg, "builtin_id")), s.editorConnected(str(cfg, "id")), nil
	}
	headers, e := editorHeaders(cfg)
	if e != nil {
		return nil, false, e
	}
	return s.discoverConnector(ctx, "", str(cfg, "url"), headers, false)
}
