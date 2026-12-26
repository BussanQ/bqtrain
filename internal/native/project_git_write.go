package native

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

var (
	errGitBranch = errors.New("分支名无效、已被占用或分支不存在")
	errGitClean  = errors.New("请先处理工作区中的未提交变更")
	errGitPaths  = errors.New("请刷新后选择有效的变更路径")
)

func safeGitURL(addr string) bool {
	if len(addr) == 0 || len(addr) > 4096 || strings.ContainsAny(addr, "\\?#") || strings.IndexFunc(addr, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return false
	}
	if !strings.Contains(addr, "://") {
		host, path, ok := strings.Cut(addr, ":")
		user, server, login := strings.Cut(host, "@")
		return ok && login && projectGitRemote.MatchString(user) && projectGitRemote.MatchString(server) && len(path) > 0 && !strings.HasPrefix(path, ":")
	}
	u, e := url.Parse(addr)
	if e != nil || u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") || u.Path == "" || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return false
	}
	if u.User != nil {
		if _, ok := u.User.Password(); ok || u.Scheme != "ssh" || !projectGitRemote.MatchString(u.User.Username()) {
			return false
		}
	}
	return u.Scheme == "https" || u.Scheme == "ssh"
}

// Only the configured destination can be contacted. A supplied URL is
// confirmation of that destination, never the source of a push command.
func (g *projectRepo) upstream() (string, string, string) {
	remote, ref := "", ""
	if g.branch != "" {
		remote = g.value("config", "--get", "branch."+g.branch+".remote")
		ref = strings.TrimPrefix(g.value("config", "--get", "branch."+g.branch+".merge"), "refs/heads/")
	}
	if remote == "" {
		remote = "origin"
	}
	if !projectGitRemote.MatchString(remote) {
		return "", "", ""
	}
	target := g.value("remote", "get-url", "--all", remote)
	if !safeGitURL(target) || target != g.value("remote", "get-url", "--push", "--all", remote) {
		return "", "", ""
	}
	if ref == "" {
		ref = g.branch
	}
	upstream := ""
	if g.validBranch(ref) {
		upstream = "refs/remotes/" + remote + "/" + ref
	}
	return remote, target, upstream
}

func (g *projectRepo) remoteAction(action string, m M) error {
	remote, target, upstream := g.upstream()
	if target == "" {
		return errGitRemote
	}
	if action != "fetch" && (g.branch != str(m, "branch") || !g.validBranch(g.branch)) {
		return errGitHead
	}
	if action == "push" || action == "update" {
		if g.head == "" || g.head != str(m, "head") {
			return errGitHead
		}
	}
	if action == "push" {
		if target != str(m, "url") {
			return errGitRemote
		}
		if e := g.run("push", "--no-verify", "--no-recurse-submodules", target, g.head+":refs/heads/"+g.branch); e != nil {
			return errGitRemote
		}
		return nil
	}
	if action == "fetch" || action == "pull" {
		if e := g.run("fetch", "--no-tags", "--no-recurse-submodules", target, "+refs/heads/*:refs/remotes/"+remote+"/*"); e != nil {
			return errGitRemote
		}
		if action == "fetch" {
			return nil
		}
	}
	if upstream == "" || g.head == "" {
		return errGitHead
	}
	if e := g.clean(); e != nil {
		return e
	}
	if e := g.run("merge", "--ff-only", "--no-edit", "--no-overwrite-ignore", upstream); e != nil {
		return errors.New("无法快进到上游分支，请在终端手动合并")
	}
	return nil
}

func (g *projectRepo) clean() error {
	files, e := g.status()
	if e != nil {
		return e
	}
	if len(files) > 0 {
		return errGitClean
	}
	return nil
}

func (g *projectRepo) paths(m M) ([]string, []string, error) {
	raw := list(m["paths"])
	if len(raw) == 0 || len(raw) > 2000 {
		return nil, nil, errGitPaths
	}
	changes, e := g.status()
	if e != nil {
		return nil, nil, e
	}
	chosen := map[string]bool{}
	count := 0
	for _, v := range raw {
		path, ok := v.(string)
		if !ok || !validGitPath(path) {
			return nil, nil, errGitPaths
		}
		chosen[path] = true
		count += len(path) + 1
		if count > 60000 {
			return nil, nil, errGitPaths
		}
	}
	keys := []string{}
	untracked := []string{}
	for _, c := range changes {
		path, old := str(c, "path"), str(c, "oldPath")
		if c["status"] == "conflicted" {
			return nil, nil, errGitBusy
		}
		if !chosen[path] {
			continue
		}
		if c["unsupported"] == true || old != "" && !chosen[old] {
			return nil, nil, errGitPaths
		}
		if old != "" {
			keys = append(keys, old)
			delete(chosen, old)
		}
		keys = append(keys, path)
		delete(chosen, path)
		if c["status"] == "untracked" {
			untracked = append(untracked, path)
		}
		if c["status"] != "deleted" {
			f, err := openWorkspaceFile(g.root, path)
			if err != nil {
				return nil, nil, errGitPaths
			}
			f.Close()
		}
	}
	if len(chosen) > 0 || len(keys) == 0 {
		return nil, nil, errGitPaths
	}
	return keys, untracked, nil
}

func (g *projectRepo) commit(m M) error {
	message := strings.TrimSpace(str(m, "message"))
	if message == "" || len(message) > 32768 || strings.ContainsRune(message, 0) {
		return errors.New("请输入提交说明")
	}
	paths, newPaths, e := g.paths(m)
	if e != nil {
		return e
	}
	if len(newPaths) > 0 {
		if e = g.run(append([]string{"add", "--intent-to-add", "--"}, newPaths...)...); e != nil {
			return e
		}
	}
	// --only preserves all staging decisions outside the explicitly chosen paths.
	if e = g.run(append([]string{"commit", "--only", "--no-verify", "--no-gpg-sign", "-m", message, "--"}, paths...)...); e != nil {
		if len(newPaths) > 0 {
			_ = g.run(append([]string{"rm", "--cached", "--ignore-unmatch", "--"}, newPaths...)...)
		}
		return errors.New("提交未完成，请检查身份、文件状态和提交说明")
	}
	return nil
}

func (g *projectRepo) undo() (M, error) {
	parents := strings.Fields(g.value("rev-list", "--parents", "-n", "1", g.head))
	if len(parents) != 2 {
		return nil, errors.New("只支持撤销有单一父提交的本地提交")
	}
	refs, e := g.output("for-each-ref", "--contains="+g.head, "--format=%(refname)", "refs/remotes")
	if e != nil || refs != "" {
		return nil, errors.New("该提交可能已推送，无法在这里撤销")
	}
	message := g.value("log", "-1", "--format=%B", g.head)
	if e = g.run("reset", "--soft", parents[1]); e != nil {
		return nil, e
	}
	return M{"message": message}, nil
}

func (s *Service) discardGit(g *projectRepo, id string, m M) (M, error) {
	paths, _, e := g.paths(m)
	if e != nil {
		return nil, e
	}
	staged, e := g.output("diff", "--cached", "--no-renames", "--name-only", "-z", "--")
	if e != nil {
		return nil, e
	}
	chosen := map[string]bool{"": true}
	for _, p := range paths {
		chosen[p] = true
	}
	for _, p := range strings.Split(staged, "\x00") {
		if !chosen[p] {
			return nil, errors.New("另有暂存变更，请先处理以便能单独恢复选中文件")
		}
	}
	before := g.value("rev-parse", "--verify", "refs/stash")
	if e = g.run(append([]string{"-c", "user.name=BQTrain", "-c", "user.email=bqtrain@localhost", "stash", "push", "--include-untracked", "--message", "BQTrain 保存的工作区变更", "--"}, paths...)...); e != nil {
		return nil, errors.New("未能保存选中的变更，请检查工作区和 Git stash 列表")
	}
	saved := g.value("rev-parse", "--verify", "refs/stash")
	if !projectGitSHA.MatchString(saved) || saved == before {
		return nil, projectConflict
	}
	if _, e = s.db.Exec("INSERT INTO bq_git_saved(project_id,identity,head,sha) VALUES(?,?,?,?)", id, g.identity, g.head, saved); e != nil {
		return nil, fmt.Errorf("变更已暂存，请从 Git stash 恢复 %s", saved)
	}
	return M{"saved": saved}, nil
}

func (s *Service) restoreGit(g *projectRepo, id string, m M) (M, error) {
	saved := str(m, "saved")
	var known bool
	if !projectGitSHA.MatchString(saved) || s.db.QueryRow("SELECT 1 FROM bq_git_saved WHERE project_id=? AND head=? AND identity=? AND sha=?", id, g.head, g.identity, saved).Scan(&known) != nil || !known {
		return nil, errors.New("该备份不属于当前项目或分支已改变")
	}
	if e := g.run("stash", "apply", "--index", saved); e != nil {
		return nil, errors.New("无法完整恢复，请检查本地冲突。原备份仍在 Git stash 中")
	}
	_, e := s.db.Exec("DELETE FROM bq_git_saved WHERE project_id=? AND sha=?", id, saved)
	return M{"saved": ""}, e
}

func (g *projectRepo) switchBranch(m M) error {
	name := str(m, "name")
	if !g.validBranch(name) {
		return errGitBranch
	}
	if e := g.clean(); e != nil {
		return e
	}
	args := []string{"checkout", "--no-overwrite-ignore", "--no-guess"}
	if remote := str(m, "remote"); remote != "" {
		if !projectGitRemote.MatchString(remote) || m["create"] == true {
			return errGitBranch
		}
		ref := "refs/remotes/" + remote + "/" + name
		if g.run("show-ref", "--verify", "--quiet", ref) != nil {
			return errGitBranch
		}
		args = append(args, "-b", name, "--track", ref)
	} else if m["create"] == true {
		args = append(args, "-b", name)
	} else {
		if g.run("show-ref", "--verify", "--quiet", "refs/heads/"+name) != nil {
			return errGitBranch
		}
		args = append(args, name)
	}
	if g.run(append(args, "--")...) != nil {
		return errGitBranch
	}
	return nil
}

func (s *Service) addGitWorktree(g *projectRepo, p M, name string) (M, error) {
	if !g.validBranch(name) || g.head == "" || g.mainDir != g.path {
		return nil, errGitBranch
	}
	title := []rune(str(p, "name") + " (" + name + ")")
	created, e := s.createProject(M{"name": string(title[:min(len(title), 200)]), "instructions": p["instructions"], "memoryMode": p["memoryMode"], "mcpServerIds": p["mcpServerIds"]})
	if e != nil {
		return nil, e
	}
	path := join(str(created, "rootPath"), "sandbox")
	done, registered := false, false
	defer func() {
		if done {
			return
		}
		if registered {
			if g.run("worktree", "remove", path) != nil {
				return
			}
		}
		s.deleteProject(created, true)
	}()
	args := []string{"worktree", "add"}
	if g.run("show-ref", "--verify", "--quiet", "refs/heads/"+name) == nil {
		args = append(args, path, name)
	} else {
		args = append(args, "--no-track", "-b", name, path, g.head)
	}
	if e = g.run(args...); e != nil {
		return nil, errGitBranch
	}
	registered = true
	gitDir, ok := strings.CutPrefix(gitSmallMarker(join(path, ".git")), "gitdir: ")
	if !ok || filepath.Dir(gitDir) != join(g.mainDir, ".git/worktrees") {
		return nil, errGitFolder
	}
	if _, e = s.db.Exec("INSERT INTO bq_git_worktrees(project_id,main_dir,identity,git_dir) VALUES(?,?,?,?)", created["id"], g.mainDir, g.identity, gitDir); e != nil {
		return nil, e
	}
	done = true
	created["worktree"] = true
	return publicProject(created), nil
}

func (s *Service) removeGitWorktree(g *projectRepo, p M) (M, error) {
	if g.path == g.mainDir || str(p, "workingFolder") != "" {
		return nil, errGitFolder
	}
	// Even ignored files are user data. Do not force Git to delete them.
	names, e := g.output("status", "--porcelain=v1", "--ignored", "--untracked-files=all")
	if e != nil || names != "" {
		return nil, errGitClean
	}
	main := *g
	main.path, main.gitDir = g.mainDir, join(g.mainDir, ".git")
	if e = main.run("worktree", "remove", g.path); e != nil {
		return nil, e
	}
	if _, e = s.db.Exec("DELETE FROM bq_git_worktrees WHERE project_id=?", p["id"]); e != nil {
		return nil, e
	}
	root, e := s.openProjectRoot(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if e = root.Mkdir("sandbox", 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return nil, e
	}
	p["worktree"] = false
	return publicProject(p), nil
}

func (s *Service) writeGit(g *projectRepo, p M, operation string, m M) (any, error) {
	if operation == "POST git/commit" || operation == "POST git/undo-commit" || operation == "POST git/discard" {
		if str(m, "head") != g.head || operation != "POST git/commit" && g.head == "" {
			return nil, errGitHead
		}
	}
	var e error
	switch operation {
	case "PUT git/identity":
		name, email := strings.TrimSpace(str(m, "name")), strings.TrimSpace(str(m, "email"))
		for _, v := range []string{name, email} {
			if v == "" || len(v) > 255 || strings.ContainsAny(v, "<>") || strings.IndexFunc(v, unicode.IsControl) >= 0 {
				return nil, errors.New("请输入有效的姓名和邮箱")
			}
		}
		if !strings.Contains(email, "@") || strings.Contains(email, " ") {
			return nil, errors.New("请输入有效的邮箱")
		}
		if e = g.run("config", "--local", "user.name", name); e == nil {
			e = g.run("config", "--local", "user.email", email)
		}
	case "POST git/draft":
		paths, _, err := g.paths(m)
		if err != nil {
			return nil, err
		}
		return M{"text": "更新 " + strings.Join(paths, "、")}, nil
	case "POST git/commit":
		e = g.commit(m)
	case "POST git/undo-commit":
		return g.undo()
	case "POST git/discard":
		return s.discardGit(g, str(p, "id"), m)
	case "POST git/restore":
		return s.restoreGit(g, str(p, "id"), m)
	case "POST git/switch":
		e = g.switchBranch(m)
	case "POST git/worktrees":
		return s.addGitWorktree(g, p, str(m, "branch"))
	case "DELETE git/worktree":
		return s.removeGitWorktree(g, p)
	case "POST git/fetch", "POST git/pull", "POST git/push", "POST git/update":
		e = g.remoteAction(strings.TrimPrefix(operation, "POST git/"), m)
	default:
		return nil, errors.New("无效的版本控制操作")
	}
	return M{"ok": e == nil}, e
}
