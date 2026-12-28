package native

import (
	"context"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestApprovedProjectFiles(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	p := workspaceRequest(t, s, "POST", "chat/projects", M{"name": "source", "id": "p"}, 200)
	workspaceRequest(
		t,
		s,
		"POST",
		"chat/threads",
		M{"id": "t", "projectId": "p", "createdAt": 1, "title": "test", "modelType": "base"},
		200,
	)
	req := M{
		"thread_id":           "t",
		"session_id":          "p",
		"sandbox_level":       "high",
		"project_file_access": "write",
		"enabled_tools":       []any{"project_read", "project_write", "project_list"},
	}
	if _, e := desktopTools(s.db, req, false); e == nil {
		t.Fatal("implicit project file access")
	}
	workspaceRequest(t, s, "PATCH", "chat/projects/p", M{"sandboxWorkingFolder": true}, 200)
	if _, e := desktopTools(s.db, req, true); e == nil {
		t.Fatal("unattended project access")
	}
	req["project_file_access"] = "read"
	if _, e := desktopTools(s.db, req, false); e == nil {
		t.Fatal("write in read-only mode")
	}
	req["project_file_access"] = "write"
	tools, e := desktopTools(s.db, req, false)
	if e != nil {
		t.Fatal(e)
	}
	edit := func(name, revision, value string) error {
		_, _, e := s.invoke(
			t.Context(),
			tools["project_write"],
			M{"path": name, "content": value, "revision": revision},
			nil,
			2048,
		)
		return e
	}
	for _, name := range []string{"./note", "../other", "/root", ".git/config", ".secret"} {
		if edit(name, "", "bad") == nil {
			t.Fatal("invalid path", name)
		}
	}
	if e = edit("notes.md", "", "初稿"); e != nil {
		t.Fatal(e)
	}
	file := join(str(p, "sandboxPath"), "notes.md")
	if data, e := os.ReadFile(file); e != nil || string(data) != "初稿" {
		t.Fatal(file, e)
	}
	result, _, e := s.invoke(t.Context(), tools["project_read"], M{"path": "notes.md"}, nil, 2048)
	if e != nil || !strings.Contains(result, scratchDigest([]byte("初稿"))) || !strings.Contains(result, "初稿") {
		t.Fatal(result, e)
	}
	if e = edit("notes.md", scratchDigest([]byte("初稿")), "改稿"); e != nil {
		t.Fatal(e)
	}
	if e = edit("notes.md", scratchDigest([]byte("初稿")), "stale"); e != projectConflict {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "PATCH", "chat/projects/p", M{"sandboxWorkingFolder": false}, 200)
	if e = edit("after.md", "", "bad"); e == nil {
		t.Fatal("revoked")
	}
}
func TestInteractiveQuestion(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	thread := queueThread(t, s)
	q := M{"thread_id": thread, "enabled_tools": []any{"ask_user"}}
	if _, e := desktopTools(s.db, q, true); e == nil {
		t.Fatal("unattended question")
	}
	if _, e := desktopTools(s.db, q, false); e != nil {
		t.Fatal(e)
	}
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	reply, e := s.approve(ctx, M{}, thread, true, true, func(start M) error {
		endpoint := "inference/tool-confirm"
		action := M{"session_id": thread, "approval_id": start["approval_id"], "decision": "allow"}
		agentAPI(t, s, "POST", endpoint, action, 400)
		action["answer"] = "请继续"
		agentAPI(t, s, "POST", endpoint, action, 200)
		agentAPI(t, s, "POST", endpoint, action, 400)
		return nil
	})
	if e != nil || !reply.allowed || reply.answer != "请继续" {
		t.Fatal(reply, e)
	}
	_, e = s.approve(ctx, M{}, thread, true, false, func(start M) error {
		agentAPI(
			t,
			s,
			"POST",
			"inference/tool-confirm",
			M{"session_id": thread, "approval_id": start["approval_id"], "decision": "allow", "answer": "not a question"},
			400,
		)
		stop()
		return nil
	})
	if e != context.Canceled {
		t.Fatal(e)
	}
}
func TestSandboxOptions(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	t.Setenv("BQTRAIN_SANDBOX_MEMORY_MIB", "4096")
	options := agentAPI(t, s, "GET", "settings/sandbox", nil, 200)
	if num(obj(options["options"]), "memoryMiB") != 4096 {
		t.Fatal(options)
	}
	r := WithClientLocation(httptest.NewRequest("PUT", "/api/settings/sandbox", nil), false, true)
	if _, e := s.sandboxHTTP(r, "", M{"options": M{"fileMiB": 16}}); e == nil {
		t.Fatal("remote override")
	}
	agentAPI(t, s, "PUT", "settings/sandbox", M{"options": M{"fileMiB": 0}}, 400)
	updated := agentAPI(t, s, "PUT", "settings/sandbox", M{"options": M{"fileMiB": 16, "memoryMiB": 1024}}, 200)
	if num(obj(updated["options"]), "fileMiB") != 16 || num(obj(updated["options"]), "memoryMiB") != 4096 {
		t.Fatal(updated)
	}
	if runtime.GOOS == "darwin" {
		probe := agentAPI(t, s, "POST", "settings/sandbox/probe", M{}, 200)
		for _, v := range list(probe["checks"]) {
			if obj(v)["available"] != true {
				t.Fatal(v)
			}
		}
	}
}
