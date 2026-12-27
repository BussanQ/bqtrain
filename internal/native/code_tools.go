package native

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Code tools are never available to unattended tasks or external API keys.
// Use a distinct per-thread scratch directory, not a linked project folder.
func codeTool(db reader, m M, name string, background bool) (toolSpec, error) {
	thread := str(m, "thread_id")
	if background || !workspaceBaseName(thread) || !scopeExists(db, "threads/"+thread) || str(m, "session_id") == "" ||
		m["sandbox_level"] != "high" {
		return toolSpec{}, noAccess
	}
	t := toolSpec{name: name, display: name, source: "scratch", remote: thread}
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
		row, e := one(db, "SELECT attachments_json FROM chat_messages WHERE thread_id=? AND id=? AND role='user'", thread, id)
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
	dir, e := s.openDataFolder(join(s.dataDir, "sandbox", t.remote), true)
	if e != nil {
		return "", nil, e
	}
	defer dir.Close()
	if len(t.files) > 0 {
		originals, e := s.openDataFolder(join(s.dataDir, "chat-originals"), false)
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
	path, e := filepath.EvalSymlinks(dir.Name())
	if e != nil {
		return "", nil, e
	}
	cmd, e := sandboxCommand(ctx, path, t.name, args)
	if e != nil {
		return "", nil, e
	}
	prepareMCP(cmd)
	cmd.Dir = path
	cmd.Env = []string{"HOME=" + path, "TMPDIR=" + path, "PATH=/usr/bin:/bin", "LANG=en_US.UTF-8"}
	cmd.WaitDelay = 2 * time.Second
	out := gitBuffer{left: budget}
	cmd.Stdout = &out
	cmd.Stderr = &out
	e = cmd.Run()
	// Do not leave a background command running after this approval.
	if cmd.Process != nil && cmd.Cancel != nil {
		_ = cmd.Cancel()
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if e != nil && out.Len() == 0 {
		return "", nil, e
	}
	text := strings.ToValidUTF8(out.String(), "")
	if out.truncated {
		text += "\n[输出已截断]"
	}
	if e != nil {
		text += fmt.Sprintf("\n%v", e)
	}
	return text, nil, nil
}
func sandboxCommand(ctx context.Context, path, name string, args M) (*exec.Cmd, error) {
	call := []string{"/bin/sh", "-c", str(args, "command")}
	if name == "python" {
		python := "/usr/bin/python3"
		if runtime.GOOS == "darwin" {
			python = "/Library/Developer/CommandLineTools/usr/bin/python3"
		}
		call = []string{python, "-IB", "-c", str(args, "code")}
	} else if name != "terminal" {
		return nil, noAccess
	}
	switch runtime.GOOS {
	case "darwin":
		// Parameters keep user-controlled paths out of the sandbox policy.
		const policy = `(version 1)
 (deny default)
 (import "dyld-support.sb")
 (allow file-map-executable (subpath "/System/Library") (subpath "/usr/lib") (subpath "/Library/Developer/CommandLineTools"))
 (allow process-exec process-fork sysctl-read file-read-metadata)
 (allow file-read* (subpath "/bin") (subpath "/usr/bin") (subpath "/usr/lib") (subpath "/usr/share") (subpath "/System/Library") (subpath "/Library/Developer/CommandLineTools") (literal "/dev/urandom") (literal "/dev/random") (literal "/dev/null"))
 (allow file-write-data (literal "/dev/null"))
 (allow file-read* file-write* (subpath (param "SCRATCH")))`
		return exec.CommandContext(
			ctx,
			"/usr/bin/sandbox-exec",
			append([]string{"-D", "SCRATCH=" + path, "-p", policy}, call...)...), nil
	case "linux":
		binary, e := exec.LookPath("bwrap")
		if e != nil {
			return nil, errors.New("代码工具需要安装 bubblewrap")
		}
		flags := []string{
			"--unshare-all",
			"--die-with-parent",
			"--new-session",
			"--ro-bind",
			"/usr",
			"/usr",
			"--symlink",
			"usr/bin",
			"/bin",
			"--symlink",
			"usr/lib",
			"/lib",
			"--symlink",
			"usr/lib64",
			"/lib64",
			"--proc",
			"/proc",
			"--dev",
			"/dev",
			"--tmpfs",
			"/tmp",
			"--bind",
			path,
			"/work",
			"--chdir",
			"/work",
			"--setenv",
			"HOME",
			"/work",
			"--setenv",
			"TMPDIR",
			"/tmp",
			"--",
		}
		return exec.CommandContext(ctx, binary, append(flags, call...)...), nil
	}
	return nil, errors.New("此平台没有已配置的代码沙盒")
}
