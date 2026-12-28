package native

import (
	"crypto/sha256"
	"os"
	"testing"
)

func TestWorkspaceFileDesktopScope(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	dir := makeChatFolder(t, s, id)
	project, e := s.createProject(M{"name": "desktop files"})
	if e != nil {
		t.Fatal(e)
	}
	projectID := str(project, "id")
	root := join(str(project, "rootPath"), "sandbox")
	if e = os.MkdirAll(join(root, "sub"), 0700); e != nil {
		t.Fatal(e)
	}
	expected := join(root, "sub", "info.txt")
	if e = os.WriteFile(expected, []byte("original"), 0600); e != nil {
		t.Fatal(e)
	}
	check := func(thread, p, path, want string) {
		t.Helper()
		var got string
		err := s.WithWorkspaceFile(thread, p, path, func(name string, info os.FileInfo) error {
			if !info.Mode().IsRegular() {
				t.Fatal(info)
			}
			got = name
			return nil
		})
		if got != want || (err != nil) != (want == "") {
			t.Fatalf("path %q, got %q (%v), want %q", path, got, err, want)
		}
	}
	check(id, "", "keep", join(dir, "keep"))
	check("", projectID, "sub/info.txt", expected)
	check(id, projectID, "keep", "")
	check("missing", "", "keep", "")
	check("", "missing", "sub/info.txt", "")
	for _, n := range []string{"sub", "./sub/info.txt", "../outside", ".git/config", ".bqtrain-download-file", "sub/../sub/info.txt", expected} {
		check("", projectID, n, "")
	}
	if os.Symlink(expected, join(dir, "linked.txt")) == nil {
		check(id, "", "linked.txt", "")
	}
	if os.Symlink("sub", join(root, "alias")) == nil {
		check("", projectID, "alias/info.txt", "")
	}
	lock := &s.workspace.scratch[sha256.Sum256([]byte(id))[0]%32]
	lock.Lock()
	check(id, "", "keep", "")
	lock.Unlock()
	s.OwnerActive = func() bool { return false }
	check(id, "", "keep", "")
	check("", projectID, "sub/info.txt", "")
}
