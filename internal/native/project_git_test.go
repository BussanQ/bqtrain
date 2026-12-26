package native

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func isolatedProjectGit(t *testing.T, s *Service) (string, string) {
	t.Helper()
	git, e := exec.LookPath("git")
	if e != nil {
		t.Skip("未安装 Git 命令行")
	}
	root := t.TempDir()
	run := func(input string, args ...string) {
		t.Helper()
		cmd := exec.Command(git, args...)
		cmd.Dir = root
		cmd.Env = gitEnv()
		cmd.Stdin = strings.NewReader(input)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("%s: %v %s", args[0], e, out)
		}
	}
	run("", "init", "-q", "-b", "main", ".")
	// A self-contained fixture, imported only into the test's temporary directory.
	subject := "初始文档"
	blob := "hello\n"
	fixture := fmt.Sprintf("blob\nmark :1\ndata %d\n%s\ncommit refs/heads/main\ncommitter Demo <demo@example.org> 1700000000 +0000\ndata %d\n%s\nM 100644 :1 demo.txt\n\ndone\n", len(blob), blob, len(subject), subject)
	run(fixture, "fast-import", "--quiet")
	run("", "reset", "--hard", "main")
	lease, e := s.GrantFolder(root)
	if e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "POST", testProjects, M{"id": "repo", "name": "仓库", "nativePathLease": lease}, 200)
	return root, testProjects + "/repo"
}

func TestWorkspaceProjectGit(t *testing.T) {
	s := testService(t)
	root, path := isolatedProjectGit(t, s)
	git := path + "/git"
	state := workspaceRequest(t, s, "GET", git, nil, 200)
	if state["branch"] != "main" || state["writable"] != true || state["identity"] != false {
		t.Fatal(state)
	}
	head := str(state, "head")
	if !projectGitSHA.MatchString(head) {
		t.Fatal(state)
	}
	workspaceRequest(t, s, "PUT", git+"/identity", M{"name": "测试", "email": "demo@example.org"}, 200)
	if e := os.WriteFile(join(root, "demo.txt"), []byte("hello\nnew\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(root, ".env"), []byte("temp"), 0600); e != nil {
		t.Fatal(e)
	}
	state = workspaceRequest(t, s, "GET", git, nil, 200)
	if state["identity"] != true || len(list(state["secret"])) != 1 {
		t.Fatal(state)
	}
	changes := workspaceRequest(t, s, "GET", path+"/changes?counts=true", nil, 200)
	if len(list(changes["changes"])) != 2 {
		t.Fatal(changes)
	}
	diff := workspaceRequest(t, s, "GET", path+"/changes/diff?path=demo.txt", nil, 200)
	if !strings.Contains(str(diff, "diff"), "+new") {
		t.Fatal(diff)
	}
	log := workspaceRequest(t, s, "GET", git+"/log", nil, 200)
	if len(list(log["commits"])) != 1 || obj(list(log["commits"])[0])["sha"] != head {
		t.Fatal(log)
	}
	detail := workspaceRequest(t, s, "GET", git+"/commits/"+head, nil, 200)
	if len(list(detail["changes"])) != 1 || obj(list(detail["changes"])[0])["status"] != "added" {
		t.Fatal(detail)
	}
	patch := workspaceRequest(t, s, "GET", git+"/commits/"+head+"/diff?path=demo.txt", nil, 200)
	if !strings.Contains(str(patch, "diff"), "+hello") {
		t.Fatal(patch)
	}
	workspaceRequest(t, s, "GET", path+"/changes/diff?path=../outside", nil, 409)
	workspaceRequest(t, s, "POST", git+"/discard", M{"head": "invalid", "paths": []string{"demo.txt"}}, 400)
	workspaceRequest(t, s, "POST", git+"/discard", M{"head": head, "paths": []string{"."}}, 400)
	workspaceRequest(t, s, "POST", git+"/push", M{"url": "file:///tmp", "branch": "main", "head": head}, 400)
	saved := workspaceRequest(t, s, "POST", git+"/discard", M{"head": head, "paths": []string{"demo.txt"}}, 200)
	if b, e := os.ReadFile(join(root, "demo.txt")); e != nil || string(b) != "hello\n" {
		t.Fatal(e, string(b))
	}
	workspaceRequest(t, s, "POST", git+"/restore", M{"saved": head}, 400)
	workspaceRequest(t, s, "POST", git+"/restore", saved, 200)
	if b, e := os.ReadFile(join(root, "demo.txt")); e != nil || string(b) != "hello\nnew\n" {
		t.Fatal(e, string(b))
	}
	workspaceRequest(t, s, "POST", git+"/restore", saved, 400)
	workspaceRequest(t, s, "POST", git+"/switch", M{"name": "--help", "create": true}, 400)
	workspaceRequest(t, s, "POST", git+"/switch", M{"name": "unstaged", "create": true}, 400)
}

func TestWorkspaceProjectGitWorktree(t *testing.T) {
	s := testService(t)
	_, path := isolatedProjectGit(t, s)
	git := path + "/git"
	workspaceRequest(t, s, "POST", git+"/switch", M{"name": "feature", "create": true}, 200)
	branches := workspaceRequest(t, s, "GET", git+"/branches", nil, 200)
	if len(list(branches["branches"])) != 2 {
		t.Fatal(branches)
	}
	workspaceRequest(t, s, "POST", git+"/switch", M{"name": "main"}, 200)
	created := workspaceRequest(t, s, "POST", git+"/worktrees", M{"branch": "feature"}, 200)
	child := testProjects + "/" + str(created, "id")
	state := workspaceRequest(t, s, "GET", child+"/git", nil, 200)
	if state["worktree"] != true || state["branch"] != "feature" {
		t.Fatal(state)
	}
	workspaceRequest(t, s, "DELETE", child+"/git/worktree", nil, 200)
	state = workspaceRequest(t, s, "GET", child+"/git", nil, 200)
	if state["writable"] != false {
		t.Fatal(state)
	}
	fresh := workspaceRequest(t, s, "POST", git+"/worktrees", M{"branch": "new-feature"}, 200)
	newProject := testProjects + "/" + str(fresh, "id")
	workspaceRequest(t, s, "DELETE", newProject+"?delete_files=true", nil, 400)
	workspaceRequest(t, s, "PUT", newProject+"/files/content", M{"path": "untracked", "text": "保留", "create": true}, 200)
	workspaceRequest(t, s, "DELETE", newProject+"/git/worktree", nil, 400)
	if b, e := os.ReadFile(join(str(fresh, "sandboxPath"), "untracked")); e != nil || string(b) != "保留" {
		t.Fatal(e, b)
	}
}

func TestWorkspaceProjectGitLimits(t *testing.T) {
	s := testService(t)
	root, path := isolatedProjectGit(t, s)
	for _, bad := range []string{"file:///tmp/repo", "https://user:secret@example.org/git", "ext::runner", "git@-proxy:repo", "ssh://-arg/repo", "https://example.org/repo?token=xyz"} {
		if safeGitURL(bad) {
			t.Fatal(bad)
		}
	}
	for _, good := range []string{"https://example.org/git/repo", "git@example.org:owner/project.git", "ssh://git@example.org/team/repo"} {
		if !safeGitURL(good) {
			t.Fatal(good)
		}
	}
	cfg, e := os.OpenFile(join(root, ".git/config"), os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = cfg.WriteString("\n[include]\n  path = ../another-file\n"); e != nil {
		t.Fatal(e)
	}
	cfg.Close()
	state := workspaceRequest(t, s, "GET", path+"/git", nil, 200)
	if state["writable"] != false || state["message"] != errGitConfig.Error() {
		t.Fatal(state)
	}
}
