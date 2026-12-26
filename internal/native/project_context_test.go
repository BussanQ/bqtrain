package native

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWorkspaceProjectMemory(t *testing.T) {
	s := testService(t)
	a, b := testProjects+"/a", testProjects+"/b"
	for _, id := range []string{"a", "b"} {
		workspaceRequest(t, s, "POST", testProjects, M{"id": id, "name": id}, 200)
	}
	for _, scope := range []string{"project", "personal"} {
		path := a + "/memory?scope=" + scope
		orig := workspaceRequest(t, s, "GET", path, nil, 200)
		if orig["text"] != "" || orig["revision"] != "" {
			t.Fatal(orig)
		}
		body := M{"text": scope, "revision": ""}
		saved := workspaceRequest(t, s, "PUT", path, body, 200)
		workspaceRequest(t, s, "PUT", path, body, 409)
		body["revision"] = saved["revision"]
		workspaceRequest(t, s, "PUT", path, body, 200)
	}
	other := workspaceRequest(t, s, "GET", b+"/memory?scope=project", nil, 200)
	if other["text"] != "" {
		t.Fatal("项目记忆跨项目泄漏", other)
	}
	if personal := workspaceRequest(t, s, "GET", b+"/memory?scope=personal", nil, 200); personal["text"] != "personal" {
		t.Fatal(personal)
	}
	for _, mode := range []struct {
		value string
		count int
	}{{"default", 2}, {"project_only", 1}, {"off", 0}} {
		workspaceRequest(t, s, "PATCH", a, M{"memoryMode": mode.value}, 200)
		items := list(workspaceRequest(t, s, "GET", a+"/context", nil, 200)["items"])
		if len(items) != mode.count {
			t.Fatal(mode.value, items)
		}
		for _, v := range items {
			if obj(v)["text"] != nil {
				t.Fatal("列表不应读取文本")
			}
		}
		if mode.value != "default" {
			workspaceRequest(t, s, "GET", a+"/memory?scope=personal", nil, 400)
		}
	}
	workspaceRequest(t, s, "GET", a+"/memory?scope=project", nil, 400)
	workspaceRequest(t, s, "DELETE", a, nil, 200)
	var count int
	if e := s.db.QueryRow("SELECT count(*) FROM bq_project_memory WHERE scope='projects/a'").Scan(&count); e != nil || count != 0 {
		t.Fatal(e, count)
	}
}

func TestWorkspaceContextSingleTurn(t *testing.T) {
	s := testService(t)
	calls := make(chan string, 4)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		calls <- string(data)
		if strings.Contains(string(data), `"stream":true`) {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"已完成\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
			return
		}
		respond(w, 200, M{"ok": true})
	}))
	defer fake.Close()
	s.models = []*server{{id: "demo", alias: "resident", base: fake.URL}}
	folder := t.TempDir()
	path := join(folder, ".agents/skills/demo")
	if e := os.MkdirAll(path, 0700); e != nil {
		t.Fatal(e)
	}
	file := join(path, "SKILL.md")
	if e := os.WriteFile(file, []byte("local-skill-only"), 0600); e != nil {
		t.Fatal(e)
	}
	os.Symlink(path, join(folder, ".agents/skills/alias"))
	os.Symlink(file, join(folder, "SKILL.md"))
	lease, e := s.GrantFolder(folder)
	if e != nil {
		t.Fatal(e)
	}
	p := workspaceRequest(t, s, "POST", testProjects, M{"id": "ctx", "name": "项目", "nativePathLease": lease}, 200)
	project := testProjects + "/ctx"
	base := project + "/context"
	if items := list(workspaceRequest(t, s, "GET", base, nil, 200)["items"]); len(items) > 0 {
		t.Fatal("默认启用目录技能")
	}
	workspaceRequest(t, s, "PATCH", project, M{"folderSkills": true, "folderSkillsFor": p["workingFolder"]}, 200)
	workspaceRequest(t, s, "PUT", project+"/memory?scope=project", M{"text": "local-memory-only", "revision": ""}, 200)
	workspaceRequest(t, s, "POST", "chat/threads", M{"id": "t", "projectId": "ctx", "modelType": "base", "title": "测试", "createdAt": 1}, 200)
	if e = putMessage(s.db, M{"id": "q", "threadId": "t", "role": "user", "content": []M{{"type": "text", "text": "hello"}}, "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	items := list(workspaceRequest(t, s, "GET", base, nil, 200)["items"])
	if len(items) != 2 || strings.Contains(encode(items), "only") {
		t.Fatal(items)
	}
	workspaceRequest(t, s, "POST", base+"/preview", M{"items": items}, 400)
	workspaceRequest(t, s, "POST", base+"/preview", M{"confirmRead": true, "items": []M{{"id": "skill:../../outside", "version": "bad"}}}, 400)
	grant := func() string {
		r := workspaceRequest(t, s, "POST", base+"/preview", M{"confirmRead": true, "items": items}, 200)
		if !strings.Contains(encode(r), "local-memory-only") || !strings.Contains(encode(r), "local-skill-only") {
			t.Fatal(r)
		}
		m := M{"preview": r["preview"], "model": "demo", "threadId": "t", "confirmUse": true}
		g := workspaceRequest(t, s, "POST", base+"/grant", m, 200)
		workspaceRequest(t, s, "POST", base+"/grant", m, 400)
		return str(g, "token")
	}
	req := M{"thread_id": "t", "session_id": "ctx", "user_message_id": "q", "model": "demo", "messages": []M{{"role": "user", "content": "hello"}}}
	endpoint := "inference/chat/completions"
	req["native_project_context"] = grant()
	req["provider_id"] = "external"
	workspaceRequest(t, s, "POST", endpoint, req, 400)
	delete(req, "provider_id")
	req["enable_tools"] = true
	workspaceRequest(t, s, "POST", endpoint, req, 400)
	req["enable_tools"] = false
	workspaceRequest(t, s, "POST", endpoint, req, 200)
	got := <-calls
	if !strings.Contains(got, "local-skill-only") || !strings.Contains(got, "local-memory-only") || strings.Contains(got, "native_project_context") {
		t.Fatal(got)
	}
	workspaceRequest(t, s, "POST", endpoint, req, 400)
	delete(req, "native_project_context")
	workspaceRequest(t, s, "POST", endpoint, req, 200)
	if got := <-calls; strings.Contains(got, "only") {
		t.Fatal("下一轮意外带入上下文", got)
	}
	req["native_project_context"] = grant()
	req["messages"] = []M{{"role": "system", "content": "原始指令"}, {"role": "user", "content": "hello"}}
	workspaceRequest(t, s, "POST", "inference/chat-runs", M{"threadId": "t", "userMessageId": "q", "assistantMessageId": "reply", "runId": "local", "requestPayload": req}, 200)
	workspaceCall(t, s, httptest.NewRequest("GET", "/api/inference/chat-runs/local/events", nil), 200)
	if turn := <-calls; !strings.Contains(turn, "原始指令") || !strings.Contains(turn, "local-skill-only") {
		t.Fatal(turn)
	}
	if result := workspaceRequest(t, s, "GET", "inference/chat-runs/local", nil, 200); result["status"] != "completed" {
		t.Fatal(result)
	}
	if history := workspaceRequest(t, s, "GET", "chat/threads/t/messages", nil, 200); strings.Contains(encode(history), "only") {
		t.Fatal("原文意外保存到消息")
	}
	req["native_project_context"] = grant()
	if e = os.WriteFile(file, []byte("changed-after-confirmation"), 0600); e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "POST", endpoint, req, 400)
	workspaceRequest(t, s, "DELETE", project+"/working-folder", nil, 200)
	workspaceRequest(t, s, "POST", base+"/preview", M{"confirmRead": true, "items": items}, 400)
	if len(calls) > 0 {
		t.Fatal("拒绝的授权仍触发了模型请求")
	}
}
