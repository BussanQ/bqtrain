package native

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	projectGitSHA    = regexp.MustCompile(`^(?:[a-f0-9]{40}|[a-f0-9]{64})$`)
	projectGitRemote = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)
	errGitFolder     = errors.New("请选择含 .git 目录的仓库根目录，或在此处创建的工作树")
	errGitConfig     = errors.New("仓库使用了外部命令、配置引用或不支持的 Git 存储，请在终端中操作")
	errGitBusy       = errors.New("项目正在生成回复或 Git 有未完成的操作，请稍后刷新")
	errGitHead       = errors.New("当前分支或提交已经改变，请刷新后确认")
	errGitLimit      = errors.New("Git 输出过大，请在终端中缩小变更范围")
	errGitRemote     = errors.New("未找到可用的 HTTPS 或 SSH 远端，请检查地址和认证设置")
)

// The desktop never invokes a shell or accepts arbitrary Git arguments.
// Restrict Git to the selected repository, including when it has a parent repo.
type projectRepo struct {
	ctx                                  context.Context
	git, path, gitDir, mainDir, identity string
	root                                 *os.Root
	head, branch                         string
}

type gitBuffer struct {
	bytes.Buffer
	left      int
	truncated bool
}

func (b *gitBuffer) Write(p []byte) (int, error) {
	n := min(len(p), b.left)
	b.left -= n
	b.truncated = b.truncated || n < len(p)
	b.Buffer.Write(p[:n])
	return len(p), nil
}

func gitEnv() []string {
	env := []string{
		"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_LITERAL_PATHSPECS=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
		"GIT_ALLOW_PROTOCOL=https:ssh", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C", "SSH_ASKPASS_REQUIRE=never",
	}
	for _, name := range []string{"PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "WINDIR", "TMPDIR", "TEMP", "TMP", "SSH_AUTH_SOCK"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

func (g *projectRepo) command(limit int, args ...string) (string, bool, error) {
	if e := g.ctx.Err(); e != nil {
		return "", false, e
	}
	// Do not let Git read foreign global settings, launch a pager, invoke
	// hooks, sign automatically, recurse into submodules, or open prompts.
	pre := []string{"--no-pager", "--git-dir=" + g.gitDir, "--work-tree=" + g.path,
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false",
		"-c", "submodule.recurse=false", "-c", "commit.gpgSign=false", "-c", "tag.gpgSign=false",
		"-c", "credential.helper=", "-c", "core.askPass=", "-c", "diff.renames=true",
		"-c", "gc.auto=0", "-c", "maintenance.auto=false", "-c", "push.followTags=false",
		"-c", "core.sshCommand=ssh -oBatchMode=yes", "-c", "log.showSignature=false",
	}
	cmd := exec.CommandContext(g.ctx, g.git, append(pre, args...)...)
	cmd.Dir = g.path
	cmd.Env = gitEnv()
	cmd.WaitDelay = 2 * time.Second
	out := gitBuffer{left: limit}
	cmd.Stdout = &out
	// stderr can contain credentials or URLs. Give the caller a local,
	// action-specific error instead of echoing it into the webview.
	err := cmd.Run()
	if err != nil {
		if e := g.ctx.Err(); e != nil {
			return "", false, e
		}
		return "", false, errors.New("Git 操作失败，请检查分支状态、文件权限或在终端查看详情")
	}
	return out.String(), out.truncated, nil
}

func (g *projectRepo) output(args ...string) (string, error) {
	v, over, e := g.command(8<<20, args...)
	if over {
		return "", errGitLimit
	}
	return v, e
}

func (g *projectRepo) value(args ...string) string {
	v, err := g.output(args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}

func (g *projectRepo) run(args ...string) error { _, e := g.output(args...); return e }

func (g *projectRepo) validateConfig() error {
	common := filepath.Join(g.mainDir, ".git")
	for _, name := range []string{"config.worktree", "commondir", "objects/info/alternates", "objects/info/http-alternates"} {
		if _, e := os.Lstat(join(common, name)); !errors.Is(e, os.ErrNotExist) {
			return errGitConfig
		}
	}
	for _, name := range []string{"config", "HEAD", "objects", "refs", "index", "objects/info", "objects/pack", "logs", "packed-refs", "worktrees"} {
		st, e := os.Lstat(join(common, name))
		if errors.Is(e, os.ErrNotExist) && name != "config" && name != "HEAD" && name != "objects" {
			continue
		}
		if e != nil || st.Mode()&os.ModeSymlink != 0 || (!st.Mode().IsRegular() && !st.IsDir()) {
			return errGitConfig
		}
	}
	raw, e := g.output("config", "--file", join(common, "config"), "--no-includes", "--null", "--name-only", "--list")
	if e != nil {
		return errGitConfig
	}
	for _, k := range strings.Split(strings.ToLower(raw), "\x00") {
		if k == "core.worktree" || k == "core.sshcommand" || k == "core.gitproxy" || k == "extensions.worktreeconfig" ||
			k == "extensions.partialclone" {
			return errGitConfig
		}
		for _, prefix := range []string{"include.", "includeif.", "filter.", "url.", "alias.", "protocol.", "http.", "credential.", "gpg."} {
			if strings.HasPrefix(k, prefix) {
				return errGitConfig
			}
		}
		if strings.HasPrefix(k, "remote.") &&
			!(strings.HasSuffix(k, ".url") || strings.HasSuffix(k, ".pushurl") || strings.HasSuffix(k, ".fetch") || strings.HasSuffix(k, ".tagopt") || strings.HasSuffix(k, ".prune")) {
			return errGitConfig
		}
		if strings.HasPrefix(k, "merge.") && strings.HasSuffix(k, ".driver") {
			return errGitConfig
		}
		if strings.HasPrefix(k, "diff.") &&
			(strings.HasSuffix(k, ".command") || strings.HasSuffix(k, ".textconv") || k == "diff.external") {
			return errGitConfig
		}
	}
	return nil
}

func gitSmallMarker(path string) string {
	info, e := os.Lstat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return ""
	}
	data, e := os.ReadFile(path)
	if e != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (s *Service) openProjectRepo(ctx context.Context, p M, root *os.Root) (*projectRepo, error) {
	marker, e := root.Lstat(".git")
	if e != nil {
		return nil, errGitFolder
	}
	git, e := exec.LookPath("git")
	if e != nil {
		return nil, errors.New("请先安装 Git 命令行工具")
	}
	path, e := filepath.EvalSymlinks(root.Name())
	if e != nil {
		return nil, errGitFolder
	}
	identity, e := rootIdentity(root)
	if e != nil {
		return nil, e
	}
	g := &projectRepo{
		ctx:      ctx,
		git:      git,
		path:     path,
		mainDir:  path,
		gitDir:   join(path, ".git"),
		identity: identity,
		root:     root,
	}
	switch {
	case marker.IsDir():
	case marker.Mode().IsRegular() && str(p, "workingFolder") == "":
		var mainID string
		if e = s.db.QueryRow("SELECT main_dir,identity,git_dir FROM bq_git_worktrees WHERE project_id=?", p["id"]).Scan(&g.mainDir, &mainID, &g.gitDir); e != nil {
			return nil, errGitFolder
		}
		orig, e := openPickedFolder(g.mainDir, mainID)
		if e != nil {
			return nil, e
		}
		orig.Close()
		if filepath.Dir(g.gitDir) != join(g.mainDir, ".git/worktrees") ||
			gitSmallMarker(join(path, ".git")) != "gitdir: "+g.gitDir ||
			gitSmallMarker(join(g.gitDir, "gitdir")) != join(path, ".git") ||
			gitSmallMarker(join(g.gitDir, "commondir")) != "../.." {
			return nil, errGitFolder
		}
		for _, name := range []string{join(g.mainDir, ".git"), g.gitDir} {
			st, e := os.Lstat(name)
			if e != nil || !st.IsDir() {
				return nil, errGitFolder
			}
		}
	default:
		return nil, errGitFolder
	}
	if e = g.validateConfig(); e != nil {
		return nil, e
	}
	top := g.value("rev-parse", "--show-toplevel")
	st, e := os.Stat(top)
	pinned, err := root.Stat(".")
	if e != nil || err != nil || !os.SameFile(st, pinned) {
		return nil, errGitFolder
	}
	g.head = g.value("rev-parse", "--verify", "HEAD^{commit}")
	g.branch = strings.TrimPrefix(g.value("symbolic-ref", "-q", "HEAD"), "refs/heads/")
	if g.head != "" && !projectGitSHA.MatchString(g.head) {
		return nil, errGitFolder
	}
	return g, nil
}

func (g *projectRepo) operation() string {
	for _, name := range []string{"index.lock", "rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "BISECT_LOG", "sequencer"} {
		if _, e := os.Lstat(join(g.gitDir, name)); !errors.Is(e, os.ErrNotExist) {
			return name
		}
	}
	return ""
}

func (g *projectRepo) validBranch(name string) bool {
	if len(name) == 0 || len(name) > 200 || !utf8.ValidString(name) || strings.HasPrefix(name, "-") || name == "HEAD" ||
		name == "@" ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	return g.run("check-ref-format", "refs/heads/"+name) == nil
}

func (g *projectRepo) state(replies []string, archived bool) (M, error) {
	changed, err := g.status()
	if err != nil {
		return nil, err
	}
	secret, large := []string{}, []string{}
	for _, c := range changed {
		path := str(c, "path")
		private, big := g.sensitive(path)
		if private {
			secret = append(secret, path)
		} else if big {
			large = append(large, path)
		}
	}
	id := g.value("config", "--get", "user.name") != "" && g.value("config", "--get", "user.email") != ""
	state := M{
		"writable":  true,
		"archived":  archived,
		"operation": g.operation(),
		"replying":  replies,
		"head":      g.head,
		"branch":    g.branch,
		"identity":  id,
		"secret":    secret,
		"large":     large,
		"leftOut":   len(secret) + len(large),
		"worktree":  g.path != g.mainDir,
		"ahead":     0,
		"behind":    0,
		"incoming":  false,
		"canUpdate": false,
	}
	if g.head == "" {
		state["head"] = nil
	}
	remote, addr, upstream := g.upstream()
	if addr != "" {
		state["remote"], state["remoteUrl"] = remote, addr
		g.reviewState(state, remote, addr)
		if g.head != "" && upstream != "" {
			counts := strings.Fields(g.value("rev-list", "--left-right", "--count", g.head+"..."+upstream))
			if len(counts) == 2 {
				ahead, _ := strconv.Atoi(counts[0])
				behind, _ := strconv.Atoi(counts[1])
				state["ahead"], state["behind"], state["incoming"], state["canUpdate"] = ahead, behind, behind > 0, ahead == 0 &&
					len(changed) == 0
			}
		}
	}
	return state, nil
}

func (s *Service) projectGit(_ http.ResponseWriter, r *http.Request, p M, action string, m M) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	isState := r.Method == "GET" && action == "git"
	root, e := s.projectDir(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	g, e := s.openProjectRepo(ctx, p, root)
	if e != nil {
		if isState {
			return M{"writable": false, "message": e.Error()}, nil
		}
		if r.Method == "GET" && action == "changes" && errors.Is(e, errGitFolder) {
			return M{"repo": false, "changes": []M{}, "truncated": false}, nil
		}
		return nil, e
	}
	id := str(p, "id")
	if isState {
		st, e := g.state(s.projectReplies(id), p["archived"] == true)
		if e == nil {
			var saved string
			if s.db.QueryRow("SELECT sha FROM bq_git_saved WHERE project_id=? AND identity=? AND head=? ORDER BY rowid DESC LIMIT 1", id, g.identity, g.head).
				Scan(&saved) ==
				nil {
				st["saved"] = saved
			}
		}
		return st, e
	}
	if r.Method == "GET" {
		return g.readGit(action, r.URL.Query())
	}
	if !s.owner() {
		return nil, noAccess
	}
	if p["archived"] == true {
		return nil, errors.New("请先恢复该项目")
	}
	if len(s.projectReplies(id)) > 0 || g.operation() != "" {
		return nil, errGitBusy
	}
	return s.writeGit(g, p, r.Method+" "+action, m)
}
