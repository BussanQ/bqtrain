package native

import (
	"crypto/sha256"
	"os"
	"testing"
)

func makeChatFolder(t *testing.T, s *Service, id string) string {
	t.Helper()
	path := join(s.root, workspaceDir, "sandbox", id)
	if e := os.MkdirAll(path, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(path, "keep"), []byte("sample"), 0600); e != nil {
		t.Fatal(e)
	}
	return path
}
func TestChatCleanupTransaction(t *testing.T) {
	s := testService(t)
	first, other, unrelated := queueThread(t, s), queueThread(t, s), queueThread(t, s)
	path, second, kept := makeChatFolder(t, s, first), makeChatFolder(t, s, other), makeChatFolder(t, s, unrelated)
	if _, e := s.db.Exec("UPDATE chat_threads SET pair_id='pair' WHERE id=? OR id=?", first, other); e != nil {
		t.Fatal(e)
	}
	body := M{"ids": []string{first}, "action": "delete", "confirmed": true, "delete_sandbox": true}
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	body["confirm_sandbox"] = true
	lock := &s.workspace.scratch[sha256.Sum256([]byte(first))[0]%32]
	lock.Lock()
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	lock.Unlock()
	// Force a late SQLite failure after the directories have been staged.
	if _, e := s.db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON chat_threads BEGIN SELECT raise(ABORT,'test rollback'); END`); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	if _, e := s.db.Exec("DROP TRIGGER fail_delete"); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{path, second, kept} {
		if b, e := os.ReadFile(join(dir, "keep")); e != nil || string(b) != "sample" {
			t.Fatal("missing file", e)
		}
	}
	if !scopeExists(s.db, "threads/"+first) || !scopeExists(s.db, "threads/"+other) {
		t.Fatal("db changed after failure")
	}
	report := agentAPI(t, s, "PATCH", "chat/threads", body, 200)
	if num(report, "sandboxes") != 2 || num(report, "cleanup_failed") != 0 {
		t.Fatal(report)
	}
	for _, dir := range []string{path, second} {
		if _, e := os.Stat(dir); !os.IsNotExist(e) {
			t.Fatal(dir, e)
		}
	}
	agentAPI(t, s, "PATCH", "chat/threads", M{"action": "delete", "confirmed": true, "ids": []string{unrelated}}, 200)
	if _, e := os.Stat(join(kept, "keep")); e != nil {
		t.Fatal("default deletion removed files")
	}
}
func TestChatCleanupBoundaries(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	path := makeChatFolder(t, s, id)
	project, e := s.createProject(M{"name": "protected"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("UPDATE chat_projects SET working_folder=? WHERE id=?", path, project["id"]); e != nil {
		t.Fatal(e)
	}
	body := M{"ids": []string{id}, "action": "delete", "confirmed": true, "delete_sandbox": true, "confirm_sandbox": true}
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	if !scopeExists(s.db, "threads/"+id) {
		t.Fatal("protected folder not checked")
	}
	if _, e = s.db.Exec("UPDATE chat_projects SET working_folder=NULL WHERE id=?", project["id"]); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`UPDATE chat_messages SET metadata_json='{"generationSettled":false}' WHERE thread_id=?`, id); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	if _, e = s.db.Exec(`UPDATE chat_messages SET metadata_json='{}' WHERE thread_id=?`, id); e != nil {
		t.Fatal(e)
	}
	link := queueThread(t, s)
	if e = os.Symlink(path, join(s.root, workspaceDir, "sandbox", link)); e != nil {
		t.Skip("symlinks unavailable")
	}
	body["ids"] = []string{link}
	agentAPI(t, s, "PATCH", "chat/threads", body, 400)
	if _, e = os.Stat(join(path, "keep")); e != nil {
		t.Fatal("symlink followed")
	}
}

func TestChatCleanupLinkedPaths(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	root := makeChatFolder(t, s, id)
	body := M{"ids": []string{id}, "action": "delete", "confirmed": true, "delete_sandbox": true, "confirm_sandbox": true}
	try := func() {
		agentAPI(t, s, "PATCH", "chat/threads", body, 400)
		if _, e := os.Stat(join(root, "keep")); e != nil || !scopeExists(s.db, "threads/"+id) {
			t.Fatal("removed shared data", e)
		}
	}
	if _, e := s.db.Exec("INSERT INTO bq_books VALUES('bk','name','',?)", now()); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec("INSERT INTO bq_book_links(id,book_id,path,identity,name,auto_sync) VALUES('link','bk',?,'fixture','folder',0)", join(root, "doc")); e != nil {
		t.Fatal(e)
	}
	try()
	if _, e := s.db.Exec("DELETE FROM bq_book_links WHERE id='link'"); e != nil {
		t.Fatal(e)
	}
	if e := s.set("library.locations", M{"uploads": M{"path": root}}); e != nil {
		t.Fatal(e)
	}
	try()
	if e := s.set("library.locations", M{}); e != nil {
		t.Fatal(e)
	}
	if e := putThread(s.db, M{"id": "Alias", "modelType": "base", "title": "other", "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	if e := putThread(s.db, M{"id": "alias", "modelType": "base", "title": "lower", "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	id = "alias"
	body["ids"] = []string{id}
	root = makeChatFolder(t, s, id)
	try()
}
