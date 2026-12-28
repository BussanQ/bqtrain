package native

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSideChatBoundary(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	other := queueThread(t, s)
	path := "chat/threads/" + id + "/side-chats"
	for n, data := range []M{
		{"role": "system", "id": "sys", "content": []M{{"type": "text", "text": "hidden system"}}},
		{"role": "user", "id": "first", "parentId": "sys", "content": []M{{"type": "text", "text": "visible text"}, {"type": "image", "image": "hidden image"}}, "attachments": []M{{"name": "hidden file"}}},
		{"role": "assistant", "id": "alternate", "parentId": "first", "content": "hidden branch"},
		{"role": "user", "id": "internal", "parentId": "first", "content": "hidden prompt", "metadata": M{"roleplay": M{"kind": "turn"}}},
		{"role": "assistant", "id": "second", "parentId": "internal", "content": []M{{"type": "reasoning", "text": "hidden thoughts"}, {"type": "tool-call", "result": "hidden tools"}, {"type": "text", "text": "visible reply"}}},
	} {
		data["createdAt"] = n + 2
		data["threadId"] = id
		if e := putMessage(s.db, data); e != nil {
			t.Fatal(e)
		}
	}
	var requests atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		raw := string(body)
		if strings.Contains(raw, "hidden") || !strings.Contains(raw, "visible reply") ||
			!strings.Contains(raw, "visible text") {
			t.Error(raw)
		}
		if requests.Add(1) > 1 && !strings.Contains(raw, "side answer") {
			t.Error(raw)
		}
		respond(w, 200, M{"choices": []M{{"message": M{"content": "side answer"}}}})
	}))
	defer mock.Close()
	s.models = []*server{{id: "tiny", base: mock.URL}}
	m := M{"tip": "second", "model": "tiny", "question": "question one"}
	review := agentAPI(t, s, "POST", path+"/review", m, 200)
	if str(review, "review") == "" || strings.Contains(encode(review), "hidden") {
		t.Fatal(review)
	}
	m["provider"] = "other"
	m["review"] = review["review"]
	m["share"] = true
	agentAPI(t, s, "POST", path, m, 400)
	delete(m, "provider")
	item := agentAPI(t, s, "POST", path, m, 200)
	if len(list(item["turns"])) != 2 || str(item, "id") == "" {
		t.Fatal(item)
	}
	m["id"], m["revision"], m["question"] = item["id"], item["revision"], "question two"
	m["tip"] = "alternate"
	next := agentAPI(t, s, "POST", path, m, 200)
	if len(list(next["turns"])) != 4 || next["tip"] != "second" {
		t.Fatal(next)
	}
	agentAPI(t, s, "POST", path, m, 400)
	if requests.Load() != 2 {
		t.Fatal(requests.Load())
	}
	agentAPI(t, s, "GET", "chat/threads/"+other+"/side-chats?id="+str(next, "id"), nil, 400)
	removed := agentAPI(t, s, "DELETE", path, next, 200)
	if list := list(agentAPI(t, s, "GET", path, nil, 200)["chats"]); len(list) != 0 {
		t.Fatal(list)
	}
	agentAPI(t, s, "POST", path+"/restore", removed, 200)
	agentAPI(t, s, "POST", path+"/restore", removed, 400)
	turns := agentAPI(t, s, "GET", path+"?id="+str(next, "id"), nil, 200)
	if len(list(turns["turns"])) != 4 {
		t.Fatal(turns)
	}
	if out := agentAPI(t, s, "GET", "chat/threads/"+id+"/messages", nil, 200); len(list(out["messages"])) != 6 ||
		strings.Contains(encode(out), "side answer") {
		t.Fatal(out)
	}
	agentAPI(t, s, "DELETE", path, turns, 200)
	if _, e := s.db.Exec("UPDATE bq_side_chats SET removed=1"); e != nil {
		t.Fatal(e)
	}
	s.cleanupSideChats(s.ctx)
	if n, e := one(s.db, "SELECT count(*) AS n FROM bq_side_chats"); e != nil || num(n, "n") != 0 {
		t.Fatal(e, n)
	}
}

func TestSideChatPlanApproval(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	id := queueThread(t, s)
	path := "chat/threads/" + id + "/plan"
	first := M{"items": []M{{"text": "first", "status": "pending"}}, "revision": ""}
	state := agentAPI(t, s, "PUT", path, first, 200)
	agentAPI(t, s, "PUT", path, first, 400)
	invalid := M{
		"revision": state["revision"],
		"items":    []M{{"text": "one", "status": "in_progress"}, {"text": "two", "status": "in_progress"}},
	}
	agentAPI(t, s, "PUT", path, invalid, 400)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body M
		json.NewDecoder(r.Body).Decode(&body)
		if obj(obj(list(body["tools"])[0])["function"])["name"] != "update_plan" {
			t.Error(body)
		}
		messages := list(body["messages"])
		w.Header().Set("Content-Type", "text/event-stream")
		args := M{"items": []M{{"text": "first", "status": "completed"}, {"text": "second", "status": "pending"}}}
		delta := M{
			"tool_calls": []M{
				{"index": 0, "id": "update", "function": M{"name": "update_plan", "arguments": encode(args)}},
			},
		}
		reason := "tool_calls"
		if obj(messages[len(messages)-1])["role"] == "tool" {
			delta = M{"content": "done"}
			reason = "stop"
		}
		fmt.Fprintf(
			w,
			"data: %s\n\ndata: [DONE]\n\n",
			encode(M{"choices": []M{{"delta": delta, "finish_reason": reason}}}),
		)
	}))
	defer model.Close()
	srv := &server{base: model.URL, id: "tiny", tools: true, ctx: 8192}
	req := M{
		"thread_id":       id,
		"session_id":      "session",
		"permission_mode": "auto",
		"stream":          true,
		"enabled_tools":   []any{"update_plan"},
		"messages":        []any{M{"role": "user", "content": "plan"}},
	}
	if _, e := desktopTools(s.db, req, true); e == nil {
		t.Fatal("background plan update")
	}
	for _, action := range []string{"deny", "conflict", "allow"} {
		asked := false
		_, _, e := s.agentLoop(t.Context(), srv, req, nil, func(chunk M) error {
			if chunk["type"] == "tool_start" {
				asked = true
				decision := action
				if action == "conflict" {
					first["revision"] = state["revision"]
					agentAPI(t, s, "PUT", path, first, 200)
					decision = "allow"
				}
				agentAPI(
					t,
					s,
					"POST",
					"inference/tool-confirm",
					M{"session_id": "session", "approval_id": chunk["approval_id"], "decision": decision},
					200,
				)
			}
			return nil
		})
		if !asked || (action == "conflict") != (e != nil) {
			t.Fatal(action, asked, e)
		}
		items := list(agentAPI(t, s, "GET", path, nil, 200)["items"])
		if (len(items) == 2) != (action == "allow") {
			t.Fatal(action, items)
		}
	}
}
