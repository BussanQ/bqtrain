package native

import (
	"os"
	"strings"
	"testing"
)

func TestChatRewind(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	thread := queueThread(t, s)
	prefix := "chat/threads/" + thread + "/"
	msg := func(id, role, parent, body string) {
		t.Helper()
		if err := putMessage(s.db, M{"id": id, "parentId": parent, "threadId": thread, "role": role, "createdAt": now(), "content": []M{{"type": "text", "text": body}}}); err != nil {
			t.Fatal(err)
		}
	}
	tool, err := codeTool(s.db, M{"thread_id": thread, "session_id": thread, "sandbox_level": "high"}, "edit_file", false)
	if err != nil {
		t.Fatal(err)
	}
	write := func(user, path, text string) {
		tool.user = user
		if _, _, err := s.runCode(t.Context(), tool, M{"filename": path, "content": text}, 128); err != nil {
			t.Fatal(err)
		}
	}
	msg("one", "user", "parent-"+thread, "first")
	write("one", "data.txt", "first")
	msg("reply", "assistant", "one", "initial answer")
	msg("two", "user", "reply", "second")
	write("two", "data.txt", "updated")
	write("two", "data.txt", "last")
	write("two", "new.txt", "new")
	msg("result", "assistant", "two", "done")
	if items := list(agentAPI(t, s, "GET", prefix+"files", nil, 200)["files"]); len(items) != 2 {
		t.Fatal(items)
	}
	edits := agentAPI(t, s, "GET", prefix+"edits?scope=latest", nil, 200)
	if len(list(edits["files"])) != 2 || edits["latest"] != "two" {
		t.Fatal(edits)
	}
	diff := agentAPI(t, s, "GET", prefix+"edits?scope=latest&path=data.txt", nil, 200)
	if !strings.Contains(str(diff, "diff"), "-first") || !strings.Contains(str(diff, "diff"), "+last") {
		t.Fatal(diff)
	}
	values := M{"through": "two", "tip": "result", "mode": "both", "action": "preview"}
	plan := agentAPI(t, s, "POST", prefix+"rewind", values, 200)
	if len(list(plan["changes"])) != 2 {
		t.Fatal(plan)
	}
	values["action"], values["fingerprint"] = "apply", plan["fingerprint"]
	agentAPI(t, s, "POST", prefix+"rewind", values, 200)
	root := join(s.root, workspaceDir, "sandbox", thread)
	if string(smallFile(join(root, "data.txt"))) != "first" {
		t.Fatal("restore")
	}
	if _, e := os.Stat(join(root, "new.txt")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if state := agentAPI(t, s, "GET", prefix+"messages", nil, 200); state["tip"] != "two" ||
		len(list(state["messages"])) != 5 {
		t.Fatal(state)
	}
	agentAPI(t, s, "POST", prefix+"rewind", M{"action": "undo", "fingerprint": plan["fingerprint"]}, 200)
	if string(smallFile(join(root, "data.txt"))) != "last" || string(smallFile(join(root, "new.txt"))) != "new" {
		t.Fatal("undo did not restore files")
	}
	if err := os.WriteFile(join(root, "new.txt"), []byte("keep me"), 0600); err != nil {
		t.Fatal(err)
	}
	agentAPI(t, s, "POST", prefix+"rewind", values, 400)
	values["action"] = "preview"
	plan = agentAPI(t, s, "POST", prefix+"rewind", values, 200)
	if !strings.Contains(encode(plan), "其他操作") {
		t.Fatal(plan)
	}
	values["action"], values["fingerprint"] = "apply", plan["fingerprint"]
	if result := agentAPI(t, s, "POST", prefix+"rewind", values, 200); num(result, "restored") != 1 ||
		string(smallFile(join(root, "new.txt"))) != "keep me" {
		t.Fatal(result)
	}
}

func TestChatDirectoryEdits(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	prefix := "chat/threads/" + thread + "/workdir/"
	agentAPI(t, s, "POST", prefix+"tree", M{"kind": "dir", "path": "sub"}, 200)
	agentAPI(t, s, "PUT", prefix+"content", M{"path": "sub/note.txt", "create": true, "text": "one"}, 200)
	listing := agentAPI(t, s, "GET", prefix+"tree?path=sub", nil, 200)
	if listing["root"] != nil || len(list(listing["entries"])) != 1 {
		t.Fatal(listing)
	}
	stamp := obj(list(listing["entries"])[0])["fingerprint"]
	agentAPI(t, s, "PUT", prefix+"content", M{"path": "sub/note.txt", "fingerprint": stamp, "text": "new one"}, 200)
	agentAPI(t, s, "PUT", prefix+"content", M{"path": "sub/note.txt", "fingerprint": stamp, "text": "stale"}, 400)
	agentAPI(t, s, "PUT", prefix+"content", M{"path": "../unrelated", "create": true, "text": "unauthorized"}, 400)
	agentAPI(t, s, "GET", prefix+"tree?path=..", nil, 400)
}
