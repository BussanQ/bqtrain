package native

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"
)

const trustedFolderKey = "bq_trusted_folders"

func (s *Service) trustedFolders(r *http.Request, m M) (M, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	items := settingMap(s.db, trustedFolderKey)
	switch r.Method {
	case "GET":
	case "POST":
		if m["confirmed"] != true {
			return nil, noAccess
		}
		if len(items) >= 32 {
			return nil, errors.New("最多可以信任 32 个文件夹")
		}
		g, e := s.consumeFolder(str(m, "lease"))
		if e != nil {
			return nil, e
		}
		if strings.TrimSpace(g.path) != g.path || strings.ContainsAny(g.path, "\x00\r\n") {
			return nil, errors.New("请重新选择有效的文件夹")
		}
		identity, e := g.identity()
		if e != nil {
			return nil, e
		}
		for _, entry := range items {
			prior := obj(entry)
			if prior["path"] == g.path || prior["identity"] == identity {
				return nil, errors.New("此文件夹已在列表中，请先移除再添加")
			}
		}
		items[randomID()] = M{"path": g.path, "identity": identity}
	case "DELETE":
		key := str(m, "id")
		if items[key] == nil {
			return nil, noAccess
		}
		delete(items, key)
	default:
		return nil, pass
	}
	if r.Method != "GET" {
		if !s.owner() {
			return nil, noAccess
		}
		if e := s.set(trustedFolderKey, items); e != nil {
			return nil, e
		}
		if r.Method == "DELETE" {
			s.revoke("trusted:" + str(m, "id"))
		}
	}
	list := []M{}
	for k, raw := range items {
		row := obj(raw)
		path := str(row, "path")
		dir, e := openPickedFolder(path, str(row, "identity"))
		if e == nil {
			dir.Close()
		}
		list = append(list, M{"id": k, "path": path, "name": filepath.Base(path), "available": e == nil})
	}
	slices.SortFunc(list, func(a, b M) int { return strings.Compare(str(a, "path"), str(b, "path")) })
	return M{"folders": list}, nil
}

func trustedTool(db reader, m M, name string, background bool) (toolSpec, error) {
	thread, id := str(m, "thread_id"), str(m, "trusted_folder")
	if background || id == "" || !workspaceBaseName(thread) || !scopeExists(db, "threads/"+thread) || m["sandbox_level"] != "high" ||
		str(m, "session_id") == "" || str(m, "provider_id") != "" || str(m, "external_model") != "" ||
		m["provider_base_url"] != nil ||
		m["computer_session"] != nil {
		return toolSpec{}, noAccess
	}
	folder := obj(settingMap(db, trustedFolderKey)[id])
	if str(folder, "identity") == "" {
		return toolSpec{}, noAccess
	}
	options, _, e := sandboxOptions(db)
	if e != nil {
		return toolSpec{}, e
	}
	t := toolSpec{
		name:     name,
		display:  name,
		source:   "trusted",
		thread:   thread,
		user:     str(m, "user_message_id"),
		remote:   id,
		revision: scratchDigest([]byte(encode([]any{folder, options}))),
		allow:    name != "trusted_write",
	}
	path := toolString(2048)
	switch name {
	case "trusted_list":
		t.description = "List files in the user-selected trusted folder. Use a relative path, or '.' for its root."
		t.schema = toolParameters(M{"path": path}, "path")
	case "trusted_read":
		t.description = "Read a visible UTF-8 file in the selected trusted folder. Relative paths only. Returns a revision."
		t.schema = toolParameters(
			M{"path": path, "offset": M{"type": "integer", "minimum": float64(0), "maximum": float64(scratchLimit)}},
			"path",
		)
	case "trusted_run":
		t.description = "Run the exact revision of a trusted standalone Python or shell script in the isolated chat directory. Use the revision from trusted_read. No shell arguments, host working directory, credentials or network access."
		t.schema = toolParameters(M{"path": path, "revision": toolString(64)}, "path", "revision")
	case "trusted_write":
		t.description = "Write one UTF-8 file in the selected trusted folder, after explicit user approval. Provide the exact revision from trusted_read or an empty revision to create a new file."
		t.schema = toolParameters(
			M{"path": path, "content": toolString(65536), "revision": toolString(64)},
			"path",
			"content",
			"revision",
		)
	default:
		return toolSpec{}, noAccess
	}
	return t, nil
}

// Scripts are copied from a regular file, with no interpolation of paths or
// model-supplied arguments. Never mount a trusted host directory read/write.
func (s *Service) invokeTrusted(
	ctx context.Context,
	t toolSpec,
	args M,
	budget int,
	run executeCode,
) (string, []M, error) {
	if s.member != nil || !s.cfg.Tools || !s.owner() || ctx.Err() != nil || location(ctx).Remote || t.source != "trusted" ||
		!workspaceBaseName(t.thread) || budget < 128 ||
		!scopeExists(s.db, "threads/"+t.thread) ||
		!t.accepts(args) {
		return "", nil, noAccess
	}
	path := str(args, "path")
	if !allowedToolFile(path, t.name == "trusted_list") {
		return "", nil, noAccess
	}
	// Serialize authorization changes with the file operation. Release the
	// settings lock before a potentially long script; cancellation then applies
	// through the agent's registered resources.
	s.settingsMu.Lock()
	locked := true
	defer func() {
		if locked {
			s.settingsMu.Unlock()
		}
	}()
	folder := obj(settingMap(s.db, trustedFolderKey)[t.remote])
	options, _, e := sandboxOptions(s.db)
	if e != nil || str(folder, "identity") == "" || t.revision != scratchDigest([]byte(encode([]any{folder, options}))) {
		return "", nil, noAccess
	}
	dir, e := openPickedFolder(str(folder, "path"), str(folder, "identity"))
	if e != nil {
		return "", nil, projectConflict
	}
	defer dir.Close()
	switch t.name {
	case "trusted_list", "trusted_read", "trusted_write":
		if t.name == "trusted_write" {
			if t.allow {
				return "", nil, noAccess
			}
			s.workspace.projects.Lock()
			defer s.workspace.projects.Unlock()
		}
		return fileOperation(ctx, dir, path, t.name == "trusted_list", t.name == "trusted_write", args, budget)
	case "trusted_run":
		file, _ := scratchRead(dir, path)
		if file.digest == "" || file.digest == untracked || file.digest != str(args, "revision") {
			return "", nil, projectConflict
		}
		if len(file.data) > 65536 || !utf8.Valid(file.data) || strings.IndexByte(string(file.data), 0) >= 0 {
			return "", nil, errors.New("请选择不超过 64 KiB 的 UTF-8 独立脚本")
		}
		ext := strings.ToLower(filepath.Ext(path))
		tool, field := "python", "code"
		if ext != ".py" {
			if runtime.GOOS == "windows" && ext != ".cmd" && ext != ".bat" || runtime.GOOS != "windows" && ext != ".sh" {
				return "", nil, errors.New("仅可运行 Python 或当前系统支持的终端脚本")
			}
			tool, field = "terminal", "command"
		}
		locked = false
		s.settingsMu.Unlock()
		if ctx.Err() != nil {
			return "", nil, noAccess
		}
		return run(
			ctx,
			toolSpec{name: tool, source: "scratch", remote: t.thread, user: t.user, revision: encode(options)},
			M{field: string(file.data)},
			budget,
		)
	}
	return "", nil, noAccess
}
