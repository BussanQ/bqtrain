package native

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

func validGitPath(path string) bool {
	if path == "" || len(path) > 4096 {
		return false
	}
	for _, part := range strings.Split(path, "/") {
		if !workspaceBaseName(part) {
			return false
		}
	}
	return true
}

func gitChanges(raw string, porcelain bool) ([]M, error) {
	changes := []M{}
	fields := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	if raw == "" {
		return changes, nil
	}
	for i := 0; i < len(fields); i++ {
		code, path := fields[i], ""
		if porcelain {
			if len(code) < 4 {
				return nil, errGitLimit
			}
			path, code = code[3:], code[:2]
		} else {
			i++
			if i >= len(fields) {
				return nil, errGitLimit
			}
			path = fields[i]
		}
		status := "modified"
		old := ""
		switch {
		case code == "??":
			status = "untracked"
		case strings.Contains(code, "U") || code == "AA" || code == "DD":
			status = "conflicted"
		case strings.ContainsAny(code, "RC"):
			i++
			if i >= len(fields) {
				return nil, errGitLimit
			}
			old = fields[i]
			if !porcelain {
				old, path = path, old
			}
			status = "renamed"
		case strings.Contains(code, "D"):
			status = "deleted"
		case strings.Contains(code, "A"):
			status = "added"
		}
		v := M{"path": path, "status": status}
		if old != "" {
			v["oldPath"] = old
		}
		if !validGitPath(path) || old != "" && !validGitPath(old) {
			// A path that cannot survive UTF-8 JSON round trips must never
			// become an argument to a later write operation.
			v["unsupported"] = true
		}
		changes = append(changes, v)
	}
	return changes, nil
}

func (g *projectRepo) status() ([]M, error) {
	raw, e := g.output("status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignore-submodules=all")
	if e != nil {
		return nil, e
	}
	return gitChanges(raw, true)
}

func (g *projectRepo) sensitive(path string) (bool, bool) {
	lower := strings.ToLower(filepath.Base(path))
	if !validGitPath(path) {
		return true, false
	}
	private := strings.HasPrefix(lower, ".env") || strings.Contains(lower, "secret") ||
		strings.Contains(lower, "credential") ||
		strings.HasPrefix(lower, "id_rsa") ||
		strings.HasPrefix(lower, "id_ed25519")
	large := false
	switch filepath.Ext(lower) {
	case ".pem", ".key", ".p12", ".pfx", ".keystore", ".kdbx", ".jks":
		private = true
	case ".gguf",
		".safetensors",
		".ckpt",
		".pth",
		".pt",
		".onnx",
		".bin",
		".parquet",
		".arrow",
		".sqlite",
		".db",
		".jsonl",
		".zip",
		".tar",
		".gz",
		".zst":
		large = true
	}
	if info, e := g.root.Lstat(path); e == nil && (info.Size() > 10<<20 || !info.Mode().IsRegular()) {
		large = true
	}
	return private, large
}

func (g *projectRepo) branchBase() string {
	if g.head == "" {
		return ""
	}
	for _, ref := range []string{"@{upstream}", "refs/remotes/origin/HEAD", "refs/heads/main", "refs/heads/master"} {
		if base := g.value("merge-base", g.head, ref); projectGitSHA.MatchString(base) {
			return base
		}
	}
	return g.head
}

func (g *projectRepo) changes(scope, commit string) ([]M, []string, error) {
	if commit != "" {
		if !projectGitSHA.MatchString(commit) || g.value("cat-file", "-t", commit) != "commit" {
			return nil, nil, errGitHead
		}
		args := []string{
			"diff-tree",
			"--root",
			"-r",
			"--no-commit-id",
			"--no-ext-diff",
			"--no-textconv",
			"--first-parent",
			"-m",
			commit,
		}
		if parents := strings.Fields(g.value("rev-list", "--parents", "-n", "1", commit)); len(parents) > 1 {
			args = []string{"diff", "--no-ext-diff", "--no-textconv", parents[1], commit}
		}
		raw, e := g.output(append(args, "--name-status", "-z", "--find-renames", "--")...)
		if e != nil {
			return nil, nil, e
		}
		changes, e := gitChanges(raw, false)
		return changes, args, e
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"}
	switch scope {
	case "branch":
		if g.head == "" {
			return []M{}, args, nil
		}
		args = append(args, g.branchBase(), g.head)
		raw, e := g.output(append(args, "--name-status", "-z", "--find-renames", "--")...)
		if e != nil {
			return nil, nil, e
		}
		changes, e := gitChanges(raw, false)
		return changes, args, e
	case "", "uncommitted":
		base := g.head
		if base == "" {
			base = g.value("hash-object", "-t", "tree", "--stdin")
		}
		if !projectGitSHA.MatchString(base) {
			return nil, nil, errGitHead
		}
		changed, e := g.status()
		return changed, append(args, base), e
	default:
		return nil, nil, errors.New("无效的变更范围")
	}
}

func (g *projectRepo) untracked(path string) (data []byte, binary, over bool, err error) {
	f, e := openWorkspaceFile(g.root, path)
	if e != nil {
		return nil, false, false, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, (512<<10)+1))
	if e != nil {
		return nil, false, false, e
	}
	return b, bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b), len(b) > 512<<10, nil
}

func (g *projectRepo) changeCounts(changes []M, args []string) {
	raw, e := g.output(append(args, "--numstat", "--no-renames", "-z", "--")...)
	if e != nil {
		return
	}
	byPath := map[string][2]int{}
	for _, item := range strings.Split(raw, "\x00") {
		parts := strings.SplitN(item, "\t", 3)
		if len(parts) != 3 {
			continue
		}
		a, e := strconv.Atoi(parts[0])
		r, err := strconv.Atoi(parts[1])
		if e == nil && err == nil {
			byPath[parts[2]] = [2]int{a, r}
		}
	}
	remaining := 32
	for _, c := range changes {
		path := str(c, "path")
		if c["status"] == "untracked" && remaining > 0 && c["unsupported"] != true {
			remaining--
			b, bin, over, e := g.untracked(path)
			if e == nil && !bin && !over {
				n := bytes.Count(b, []byte("\n"))
				if len(b) != 0 && b[len(b)-1] != '\n' {
					n++
				}
				c["added"], c["removed"] = n, 0
			}
		} else if pair, found := byPath[path]; found {
			c["added"], c["removed"] = pair[0], pair[1]+byPath[str(c, "oldPath")][1]
		}
	}
}

func (g *projectRepo) changeDiff(changes []M, args []string, path string) (M, error) {
	if validGitPath(path) {
		for _, c := range changes {
			if c["path"] != path || c["unsupported"] == true {
				continue
			}
			if c["status"] == "untracked" {
				b, bin, over, e := g.untracked(path)
				if e != nil {
					return nil, e
				}
				val := ""
				if !bin && len(b) > 0 {
					val = "+" + strings.ReplaceAll(strings.TrimSuffix(string(b), "\n"), "\n", "\n+")
				}
				return M{"diff": val, "binary": bin, "truncated": over}, nil
			}
			args = append(args, "--patch", "--find-renames", "--", path)
			if old := str(c, "oldPath"); old != "" {
				args = append(args, old)
			}
			raw, over, e := g.command(1<<20, args...)
			if e != nil {
				return nil, e
			}
			binary := strings.Contains(raw, "\nBinary files ") || strings.Contains(raw, "\x00") || !utf8.ValidString(raw)
			if binary {
				raw = ""
			}
			return M{"diff": raw, "binary": binary, "truncated": over}, nil
		}
	}
	return nil, projectConflict
}

func (g *projectRepo) listBranches(filter string) (M, error) {
	raw, e := g.output(
		"for-each-ref",
		"--sort=-committerdate",
		"--format=%(refname)%00%(committerdate:unix)%00%(worktreepath)",
		"refs/heads",
		"refs/remotes",
	)
	if e != nil {
		return nil, e
	}
	list := []M{}
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Split(line, "\x00")
		if len(f) != 3 {
			continue
		}
		name, local := strings.CutPrefix(f[0], "refs/heads/")
		var remote any
		if !local {
			name = strings.TrimPrefix(name, "refs/remotes/")
			if strings.HasSuffix(name, "/HEAD") {
				continue
			}
			remote, _, _ = strings.Cut(name, "/")
		}
		if !strings.Contains(strings.ToLower(name), strings.ToLower(filter)) {
			continue
		}
		date, _ := strconv.ParseInt(f[1], 10, 64)
		list = append(
			list,
			M{"name": name, "remote": remote, "current": local && name == g.branch, "date": date, "worktree": f[2]},
		)
		if len(list) >= 500 {
			break
		}
	}
	return M{"branches": list}, nil
}

func (g *projectRepo) history(q url.Values) (M, error) {
	skip, _ := strconv.Atoi(q.Get("skip"))
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if skip < 0 || skip > 1000000 {
		return nil, errors.New("无效的提交偏移")
	}
	msgs := []M{}
	if g.head == "" && q.Get("every") != "true" {
		return M{"commits": msgs, "more": false}, nil
	}
	args := []string{
		"log",
		"-z",
		"--format=%H%x00%an%x00%at%x00%s",
		fmt.Sprint("--skip=", skip),
		fmt.Sprint("--max-count=", limit+1),
	}
	if filter := strings.TrimSpace(q.Get("q")); filter != "" {
		args = append(args, "--fixed-strings", "-i", "--grep="+filter)
	}
	if q.Get("every") == "true" {
		args = append(args, "--branches", "--remotes")
	}
	raw, e := g.output(append(args, "--")...)
	if e != nil {
		return nil, e
	}
	fields := strings.Split(raw, "\x00")
	for i := 0; i+3 < len(fields); i += 4 {
		if !projectGitSHA.MatchString(fields[i]) {
			continue
		}
		date, _ := strconv.ParseInt(fields[i+2], 10, 64)
		msgs = append(msgs, M{"sha": fields[i], "author": fields[i+1], "date": date, "subject": fields[i+3]})
	}
	return M{"commits": msgs[:min(limit, len(msgs))], "more": len(msgs) > limit}, nil
}

func (g *projectRepo) readGit(action string, q url.Values) (any, error) {
	if len(q.Get("q")) > 600 {
		return nil, errors.New("搜索内容过长")
	}
	commit, diff := "", false
	switch action {
	case "git/log":
		return g.history(q)
	case "git/branches":
		return g.listBranches(q.Get("q"))
	case "changes", "changes/diff":
		diff = action == "changes/diff"
	default:
		tail, ok := strings.CutPrefix(action, "git/commits/")
		if !ok {
			return nil, errors.New("无效的版本控制请求")
		}
		commit, diff = strings.CutSuffix(tail, "/diff")
		if !projectGitSHA.MatchString(commit) {
			return nil, errGitHead
		}
	}
	changes, args, e := g.changes(q.Get("scope"), commit)
	if e != nil {
		return nil, e
	}
	if diff {
		if q.Get("ignore_space") == "true" {
			args = append(args, "--ignore-all-space", "--ignore-blank-lines")
		}
		return g.changeDiff(changes, args, q.Get("path"))
	}
	over := len(changes) > 1000
	changes = changes[:min(len(changes), 1000)]
	if q.Get("counts") == "true" || commit != "" {
		g.changeCounts(changes, args)
	}
	out := M{"repo": true, "branch": g.branch, "changes": changes, "truncated": over}
	if q.Get("scope") == "branch" && commit == "" && g.head != "" {
		out["base"] = args[len(args)-2]
	}
	return out, nil
}
