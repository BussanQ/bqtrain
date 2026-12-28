package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"bqtrain/internal/isolate"
)

// Code tools are never available to unattended tasks or external API keys.
// Use a distinct per-thread scratch directory, not a linked project folder.
func codeTool(db reader, m M, name string, background bool) (toolSpec, error) {
	thread := str(m, "thread_id")
	if background || !workspaceBaseName(thread) || !scopeExists(db, "threads/"+thread) || str(m, "session_id") == "" ||
		m["sandbox_level"] != "high" {
		return toolSpec{}, noAccess
	}
	options, _, e := sandboxOptions(db)
	if e != nil {
		return toolSpec{}, e
	}
	t := toolSpec{
		revision: encode(options),
		name:     name,
		display:  name,
		source:   "scratch",
		remote:   thread,
		user:     str(m, "user_message_id"),
	}
	desc := map[string]string{
		"terminal":  "Run a shell command in this chat's isolated scratch folder without network access. Requires approval.",
		"python":    "Run Python in this chat's isolated scratch folder without network access. Requires approval.",
		"edit_file": "Create or replace a single UTF-8 file in this chat's scratch folder. Requires approval.",
	}
	t.description = desc[name]
	props := M{}
	required := []any{}
	field := func(k string) {
		props[k] = M{"type": "string", "minLength": float64(1), "maxLength": float64(65536)}
		required = append(required, k)
	}
	switch name {
	case "python":
		field("code")
	case "terminal":
		field("command")
	case "edit_file":
		field("filename")
		field("content")
	default:
		return toolSpec{}, noAccess
	}
	t.schema = M{"type": "object", "properties": props, "required": required, "additionalProperties": false}
	if id := str(m, "user_message_id"); id != "" && len(list(m["sandbox_attachments"])) > 0 {
		row, e := one(
			db,
			"SELECT attachments_json FROM chat_messages WHERE thread_id=? AND id=? AND role='user'",
			thread,
			id,
		)
		if e != nil {
			return toolSpec{}, noAccess
		}
		for _, i := range list(m["sandbox_attachments"]) {
			name, digest := str(obj(i), "name"), str(obj(i), "sha256")
			if !workspaceBaseName(name) || !originalDigest.MatchString(digest) {
				return toolSpec{}, noAccess
			}
			found := false
			for _, a := range list(row["attachments"]) {
				if obj(a)["name"] == name && obj(obj(a)["original"])["sha256"] == digest {
					found = true
					break
				}
			}
			if !found {
				return toolSpec{}, noAccess
			}
			t.files = append(t.files, [2]string{name, digest})
		}
	}
	return t, nil
}
func (s *Service) runCode(ctx context.Context, t toolSpec, args M, budget int) (string, []M, error) {
	if !s.owner() || !s.cfg.Tools || t.source != "scratch" || !workspaceBaseName(t.remote) ||
		!scopeExists(s.db, "threads/"+t.remote) {
		return "", nil, noAccess
	}
	lock := &s.workspace.scratch[sha256.Sum256([]byte(t.remote))[0]%32]
	if !lock.TryLock() {
		return "", nil, errors.New("文件仍在使用，请稍后重试")
	}
	defer lock.Unlock()
	options, _, e := sandboxOptions(s.db)
	if e != nil {
		return "", nil, e
	}
	if ctx.Err() != nil || t.revision != encode(options) {
		return "", nil, noAccess
	}
	if !scopeExists(s.db, "threads/"+t.remote) {
		return "", nil, noAccess
	}
	dir, e := s.openDataFolder(join(workspaceDir, "sandbox", t.remote), true)
	if e != nil {
		return "", nil, e
	}
	defer dir.Close()
	release := s.trackScratch(t, dir)
	defer release()
	if len(t.files) > 0 {
		originals, e := s.openDataFolder(join(workspaceDir, "chat-originals"), false)
		if e != nil {
			return "", nil, e
		}
		defer originals.Close()
		for _, pair := range t.files {
			if st, e := dir.Lstat(pair[0]); e == nil && st.Mode().IsRegular() {
				continue
			}
			f, e := openWorkspaceFile(originals, pair[1])
			if e != nil {
				return "", nil, e
			}
			_, e = writeWorkspaceFile(dir, pair[0], f, 64<<20, "")
			f.Close()
			if e != nil {
				return "", nil, e
			}
		}
	}
	if t.name == "edit_file" {
		name := str(args, "filename")
		if !workspaceBaseName(name) {
			return "", nil, noAccess
		}
		expected := ""
		if st, e := dir.Lstat(name); e == nil {
			if !st.Mode().IsRegular() {
				return "", nil, noAccess
			}
			expected = workspaceFingerprint(st)
		}
		n, e := writeWorkspaceFile(dir, name, strings.NewReader(str(args, "content")), 1<<20, expected)
		return fmt.Sprintf("已写入 %s（%d 字节）", name, n), nil, e
	}
	src := str(args, "command")
	if t.name == "python" {
		src = str(args, "code")
	}
	if t.host &&
		(!hostToolsAllowed() || turnMode(ctx) != "full" && turnMode(ctx) != "software" || location(ctx).Remote || s.member != nil) {
		return "", nil, noAccess
	}
	out := gitBuffer{left: scratchLimit}
	e = isolate.Run(
		ctx,
		isolate.Program{Root: s.root, Directory: dir.Name(), Tool: t.name, Host: t.host, Content: src, Options: options},
		&out,
	)
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if e != nil && out.Len() == 0 {
		return "", nil, e
	}
	text, err := codeOutput(dir, &out, e, budget)
	return text, nil, err
}
