package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode/utf8"
)

func toolString(limit float64) M { return M{"type": "string", "maxLength": limit} }
func toolParameters(fields M, required ...any) M {
	return M{"type": "object", "properties": fields, "additionalProperties": false, "required": required}
}
func questionSpec() toolSpec {
	return toolSpec{
		name:        "ask_user",
		display:     "询问用户",
		source:      "question",
		description: "Ask a concise question if a decision is required. Provide at most eight optional choices. Never request passwords or credentials.",
		schema: toolParameters(
			M{
				"question": M{"type": "string", "minLength": float64(1), "maxLength": float64(2000)},
				"options":  M{"type": "array", "maxItems": float64(8), "items": toolString(512)},
			},
			"question",
		),
	}
}

func projectVersion(p M) string {
	return scratchDigest(
		[]byte(
			encode(
				[]any{
					p["id"],
					p["updatedAt"],
					p["folderIdentity"],
					p["managedIdentity"],
					p["workingFolder"],
					p["sandboxWorkingFolder"],
					p["archived"],
				},
			),
		),
	)
}

func fileSpec(db reader, m M, name string, background bool) (toolSpec, error) {
	thread := str(m, "thread_id")
	if background || !workspaceBaseName(thread) || !scopeExists(db, "threads/"+thread) || m["sandbox_level"] != "high" ||
		str(m, "session_id") == "" {
		return toolSpec{}, noAccess
	}
	t := toolSpec{name: name, display: name, source: "files", remote: thread, user: str(m, "user_message_id")}
	label := "the current chat's scratch folder"
	if strings.HasPrefix(name, "project_") {
		id, e := projectToolScope(db, m)
		if e != nil || id == "" || m["project_file_access"] != "read" && m["project_file_access"] != "write" ||
			name == "project_write" && m["project_file_access"] != "write" {
			return toolSpec{}, noAccess
		}
		p, e := readProject(db, id)
		if e != nil || p["archived"] == true || num(p, "sandboxWorkingFolder") != 1 {
			return toolSpec{}, errors.New("请先在项目设置中允许经审批的文件工具")
		}
		t.project, t.revision = id, projectVersion(p)
		label = "the approved project folder"
	}
	path := toolString(2048)
	switch name {
	case "list_files", "project_list":
		t.description = "List visible files in " + label + ". Use '.' for the root. Requires approval."
		t.schema = toolParameters(M{"path": path}, "path")
	case "read_file", "project_read":
		t.description = "Read UTF-8 text from " + label + " at a relative path. Use offset for later bytes. Requires approval."
		t.schema = toolParameters(
			M{"path": path, "offset": M{"type": "integer", "minimum": float64(0), "maximum": float64(4 << 20)}},
			"path",
		)
	case "project_write":
		t.description = "Write one UTF-8 project file after explicit approval. For replacement pass the exact revision from project_read. Use an empty revision for a new file."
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

func allowedToolFile(path string, listing bool) bool {
	if listing && (path == "." || path == "") {
		return true
	}
	if !fs.ValidPath(path) || len(path) > 2048 {
		return false
	}
	for _, k := range strings.Split(path, "/") {
		if !projectVisible(k, false) {
			return false
		}
	}
	return true
}
func (s *Service) invokeFiles(ctx context.Context, t toolSpec, args M, budget int) (string, []M, error) {
	if !s.owner() || s.member != nil || !s.cfg.Tools || t.source != "files" || !workspaceBaseName(t.remote) ||
		budget < 128 {
		return "", nil, noAccess
	}
	name := str(args, "path")
	listing := t.name == "list_files" || t.name == "project_list"
	if !allowedToolFile(name, listing) {
		return "", nil, noAccess
	}
	var dir *os.Root
	var e error
	if t.project != "" {
		s.workspace.projects.Lock()
		defer s.workspace.projects.Unlock()
		p, err := readProject(s.db, t.project)
		thread, check := one(s.db, "SELECT project_id project FROM chat_threads WHERE id=?", t.remote)
		if err != nil || check != nil || thread["project"] != t.project || t.revision != projectVersion(p) ||
			p["archived"] == true ||
			num(p, "sandboxWorkingFolder") != 1 {
			return "", nil, noAccess
		}
		dir, e = s.projectDir(p)
	} else {
		if t.name != "list_files" && t.name != "read_file" || !scopeExists(s.db, "threads/"+t.remote) {
			return "", nil, noAccess
		}
		lock := &s.workspace.scratch[sha256.Sum256([]byte(t.remote))[0]%32]
		if !lock.TryLock() {
			return "", nil, errors.New("文件仍在使用，请稍后重试")
		}
		defer lock.Unlock()
		if !scopeExists(s.db, "threads/"+t.remote) {
			return "", nil, noAccess
		}
		dir, e = s.openDataFolder(join(workspaceDir, "sandbox", t.remote), true)
	}
	if e != nil {
		return "", nil, errors.New("无法打开已授权目录")
	}
	if t.name == "project_write" && t.project == "" {
		dir.Close()
		return "", nil, noAccess
	}
	defer dir.Close()
	return fileOperation(ctx, dir, name, listing, t.name == "project_write", args, budget)
}

func fileOperation(
	ctx context.Context,
	dir *os.Root,
	name string,
	listing, write bool,
	args M,
	budget int,
) (string, []M, error) {
	if !allowedToolFile(name, listing) || budget < 128 {
		return "", nil, noAccess
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if listing {
		content, e := listProjectFiles(dir, name, false, false)
		if e != nil {
			return "", nil, errors.New("无法列出目标目录")
		}
		entries, _ := content["entries"].([]M)
		var result strings.Builder
		for _, v := range entries {
			line := fmt.Sprintf("%s %s\n", str(v, "kind"), str(v, "name"))
			if result.Len()+len(line)+20 > budget {
				result.WriteString("[已截断]")
				break
			}
			result.WriteString(line)
		}
		if content["truncated"] == true {
			result.WriteString("…")
		}
		return result.String(), nil, nil
	}
	data, stamp := scratchRead(dir, name)
	if data.digest == untracked || !utf8.Valid(data.data) || strings.IndexByte(string(data.data), 0) >= 0 {
		return "", nil, errors.New("仅支持 4 MiB 以内的普通 UTF-8 文本")
	}
	if write {
		if str(args, "revision") != data.digest {
			return "", nil, projectConflict
		}
		parent, base, e := workspaceParent(dir, name)
		if e != nil {
			return "", nil, errors.New("文件父目录不可用")
		}
		defer parent.Close()
		n, e := writeWorkspaceFile(parent, base, strings.NewReader(str(args, "content")), 1<<20, stamp)
		if e != nil {
			return "", nil, errors.New("项目文件写入失败，请重新读取文件")
		}
		return fmt.Sprintf("已写入 %d 字节", n), nil, nil
	}
	if data.digest == "" {
		return "", nil, errors.New("文件不存在")
	}
	start := num(args, "offset")
	if start < 0 || start > len(data.data) {
		return "", nil, errors.New("偏移量超出文件范围")
	}
	for start < len(data.data) && !utf8.RuneStart(data.data[start]) {
		start++
	}
	end := min(start+budget-110, len(data.data))
	for end > start && end < len(data.data) && !utf8.RuneStart(data.data[end]) {
		end--
	}
	return fmt.Sprintf(
		"revision=%s next=%d size=%d\n%s",
		data.digest,
		end,
		len(data.data),
		data.data[start:end],
	), nil, nil
}
