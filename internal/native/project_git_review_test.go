package native

import (
	"os"
	"strings"
	"testing"
)

func TestProjectReviewAndDraft(t *testing.T) {
	if link := reviewURL("git@github.com:example/repo.git", "main", "feature/demo"); link != "https://github.com/example/repo/compare/main...feature%2Fdemo?quick_pull=1" {
		t.Fatal(link)
	}
	for _, addr := range []string{"file:///tmp/r", "https://user:password@github.com/test/r.git", "https://github.com.bad.invalid/user/name", "git@github.com:owner/../path", "https://github.com:210/owner/path"} {
		if reviewURL(addr, "main", "feature") != "" {
			t.Fatal(addr)
		}
	}
	s := testService(t)
	root, path := isolatedProjectGit(t, s)
	git := path + "/git"
	state := workspaceRequest(t, s, "GET", git, nil, 200)
	for file, text := range map[string]string{"demo.txt": "hel   lo\n", ".env": "not for prompts", "extra.txt": "extra content\n"} {
		if e := os.WriteFile(join(root, file), []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	diff := workspaceRequest(t, s, "GET", path+"/changes/diff?path=demo.txt&ignore_space=true", nil, 200)
	if str(diff, "diff") != "" {
		t.Fatal(diff)
	}
	payload := M{"head": state["head"], "paths": []string{"demo.txt", ".env", "extra.txt"}}
	names := workspaceRequest(t, s, "POST", git+"/draft", payload, 200)
	if num(names, "excluded") != 1 || strings.Contains(encode(names), "extra content") ||
		strings.Contains(encode(names), ".env") {
		t.Fatal(names)
	}
	payload["includeDiff"] = true
	preview := workspaceRequest(t, s, "POST", git+"/draft", payload, 200)
	if !strings.Contains(str(preview, "text"), "extra content") ||
		strings.Contains(str(preview, "text"), "not for prompts") {
		t.Fatal(preview)
	}
}
