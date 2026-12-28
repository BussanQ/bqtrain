package native

import (
	"os"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestFreshOwnerWorkspace(t *testing.T) {
	root := t.TempDir()
	dbPath := join(root, workspaceDir, workspaceDB)
	s, e := New(t.Context(), root, hostenv.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	_, err := s.token("workspace-token")
	s.Close()
	if err != nil {
		t.Fatal(err)
	}
	if info, e := os.Lstat(dbPath); e != nil || !info.Mode().IsRegular() {
		t.Fatal("missing workspace database")
	}
	reopened, e := New(t.Context(), root, hostenv.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	if value, err := reopened.token(""); err != nil || value != "workspace-token" {
		t.Fatal("workspace credential not retained", err)
	}
}
