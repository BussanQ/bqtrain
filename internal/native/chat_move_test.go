package native

import (
	"os"
	"testing"
	"time"
)

func TestMoveConversationPair(t *testing.T) {
	s := testService(t)
	ids := []string{queueThread(t, s), queueThread(t, s)}
	a, e := s.createProject(M{"name": "original"})
	if e != nil {
		t.Fatal(e)
	}
	b, e := s.createProject(M{"name": "next"})
	if e != nil {
		t.Fatal(e)
	}
	prior := M{
		"fileProject":        a["id"],
		"projectFileAccess":  "write",
		"projectAttachments": true,
		"permissionMode":     "auto",
		"mcpChatServerIds":   []string{"selected"},
		"mcpEnabledForChat":  true,
		"temperature":        0.6,
	}
	for _, id := range ids {
		if _, e = s.db.Exec("UPDATE chat_threads SET project_id=?,pair_id='pair',settings_json=? WHERE id=?", a["id"], encode(prior), id); e != nil {
			t.Fatal(e)
		}
	}
	token, e := s.saveProjectContext(
		projectContextGrant{thread: ids[1], project: str(a, "id"), expires: time.Now().Add(time.Minute)},
	)
	if e != nil {
		t.Fatal(e)
	}
	ctx, done := s.agentContext(t.Context(), "threads/"+ids[1])
	defer done()
	run := func(target any, title string, status int) {
		t.Helper()
		agentAPI(t, s, "PATCH", "chat/threads/"+ids[0], M{"title": title, "projectId": target}, status)
	}
	run("missing", "test", 400)
	run(b["id"], "", 400)
	if _, e = s.db.Exec("UPDATE chat_projects SET archived=1 WHERE id=?", b["id"]); e != nil {
		t.Fatal(e)
	}
	run(b["id"], "archived", 400)
	if _, e = s.db.Exec("UPDATE chat_projects SET archived=0 WHERE id=?", b["id"]); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`UPDATE chat_messages SET metadata_json='{"generationSettled":false}' WHERE thread_id=?`, ids[1]); e != nil {
		t.Fatal(e)
	}
	run(b["id"], "generating", 400)
	if _, e = s.db.Exec("UPDATE chat_messages SET metadata_json=NULL WHERE thread_id=?", ids[1]); e != nil {
		t.Fatal(e)
	}
	if ctx.Err() != nil {
		t.Fatal("revoked without a committed change")
	}
	for _, id := range ids {
		old := agentAPI(t, s, "GET", "chat/threads/"+id, nil, 200)
		if old["projectId"] != a["id"] || obj(old["settings"])["projectFileAccess"] != "write" {
			t.Fatal(old)
		}
	}
	run(b["id"], "changed", 200)
	if _, ok := s.takeProjectContext(token); ok || ctx.Err() == nil {
		t.Fatal("stale grant")
	}
	for _, id := range ids {
		got := agentAPI(t, s, "GET", "chat/threads/"+id, nil, 200)
		if got["projectId"] != b["id"] || got["title"] != "changed" || len(obj(got["settings"])) != 1 ||
			obj(got["settings"])["temperature"] != 0.6 {
			t.Fatal(got)
		}
	}
	run(nil, "detached", 200)
	if agentAPI(t, s, "GET", "chat/threads/"+ids[1], nil, 200)["projectId"] != nil {
		t.Fatal("still attached")
	}
}

func TestReopenWorkingFolder(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	dir := join(root, "chosen")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	open := func(ok int) M {
		t.Helper()
		grant, e := s.GrantFolder(dir)
		if e != nil {
			t.Fatal(e)
		}
		return agentAPI(
			t,
			s,
			"POST",
			"chat/projects",
			M{"name": "folder", "nativePathLease": grant, "reuseExisting": true, "useFolderName": true},
			ok,
		)
	}
	first := open(200)
	key := str(first, "id")
	if str(first, "name") != "chosen" {
		t.Fatal(first)
	}
	agentAPI(
		t,
		s,
		"PATCH",
		"chat/projects/"+key,
		M{"folderSkills": true, "folderSkillsFor": first["workingFolder"], "sandboxWorkingFolder": true},
		200,
	)
	if next := open(200); next["id"] != key || next["folderSkills"] != true || next["sandboxWorkingFolder"] != true {
		t.Fatal(next)
	}
	if e := os.Rename(dir, join(root, "previous")); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	open(409)
}
