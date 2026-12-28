package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatContextMemory(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	parent := "parent-" + thread
	user := func(id, body string) {
		t.Helper()
		if e := putMessage(s.db, M{"id": id, "threadId": thread, "parentId": parent, "role": "user", "content": []M{{"type": "text", "text": body}}, "createdAt": 2}); e != nil {
			t.Fatal(e)
		}
	}
	user("fact", "请记住：我使用中文回答")
	user("offbranch", "此内容属于另一个分支")
	if label := s.rememberRequest(thread, "fact"); label != "" {
		t.Fatal("opted out")
	}
	agentAPI(t, s, "PUT", "settings/learned-memory", M{"enabled": true, "auto": true, "revision": 0}, 200)
	if label := s.rememberRequest(thread, "fact"); label == "" {
		t.Fatal("missing fact")
	}
	user("private", "请记住：password is a sensitive value")
	if s.rememberRequest(thread, "private") != "" {
		t.Fatal("saved a secret")
	}
	if !strings.Contains(s.chatInstructions(thread, false), "我使用中文回答") ||
		strings.Contains(s.chatInstructions(thread, true), "我使用中文回答") {
		t.Fatal("local-only memory")
	}
	if e := putMessage(s.db, M{"id": "reply", "threadId": thread, "parentId": "fact", "role": "assistant", "content": []M{{"type": "text", "text": strings.Repeat("details ", 112)}}, "createdAt": 3}); e != nil {
		t.Fatal(e)
	}
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apply-template":
			fmt.Fprint(w, `{"prompt":"fixture"}`)
		case "/tokenize":
			fmt.Fprint(w, `{"tokens":[0,1,2,3,4]}`)
		case "/v1/chat/completions":
			fmt.Fprint(w, `{"choices":[{"message":{"content":"本机生成的摘要"}}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer model.Close()
	s.mu.Lock()
	s.models = append(s.models, &server{id: "tiny", alias: "tiny", ctx: 4096, base: model.URL})
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() }()
	req := M{"model": "tiny", "max_tokens": 128, "messages": []M{{"role": "user", "content": "检查"}}}
	stats := agentAPI(t, s, "POST", "chat/context", M{"thread": thread, "request": req}, 200)
	if stats["measured"] != true || num(stats, "tokens") != 5 || num(stats, "available") != 3963 ||
		num(obj(stats["groups"]), "memory") == 0 {
		t.Fatal(stats)
	}
	root := "chat/threads/" + thread
	compact := func(params M) M {
		params["through"] = "reply"
		return agentAPI(t, s, "POST", root+"/compact", params, 200)
	}
	info := compact(M{"budget": 128})
	if num(info, "messages") != 3 || num(info, "after") >= num(info, "before") ||
		strings.Contains(str(info, "text"), "另一个分支") {
		t.Fatal(info)
	}
	compact(M{"undo": true})
	if info = compact(M{"model": "tiny", "use_model": true}); info["text"] != "本机生成的摘要" {
		t.Fatal(info)
	}
	agentAPI(t, s, "POST", root+"/bookmark", M{"id": "fact", "enabled": true}, 200)
	if saved := list(agentAPI(t, s, "GET", "chat/bookmarks", nil, 200)["items"]); len(saved) != 1 ||
		obj(saved[0])["id"] != "fact" {
		t.Fatal(saved)
	}
	agentAPI(t, s, "PATCH", root, M{"settingsPatch": M{"memoryDisabled": true}}, 200)
	if strings.Contains(s.chatInstructions(thread, false), "我使用中文回答") {
		t.Fatal("thread memory still active")
	}
	user("disabled", "请记住：新的事实")
	if s.rememberRequest(thread, "disabled") != "" {
		t.Fatal("thread persisted a new fact")
	}
}

func TestChatMemoryScopes(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	project, e := s.createProject(M{"name": "memory", "memoryMode": "project_only"})
	if e != nil {
		t.Fatal(e)
	}
	id := str(project, "id")
	if _, e = s.db.Exec("UPDATE chat_threads SET project_id=? WHERE id=?", id, thread); e != nil {
		t.Fatal(e)
	}
	for key, value := range map[string]M{
		"bq_profile":              {"nickname": "private_name", "share_nickname": true},
		"bq_chat-memory":          {"text": "private_note", "enabled": true, "share_external": true},
		"bq_learned-memory:":      {"entries": M{"secret": "private_fact"}, "enabled": true, "share_external": true},
		"bq_learned-memory:" + id: {"entries": M{"topic": "project_detail"}, "enabled": true, "auto": true},
	} {
		if e = s.set(key, value); e != nil {
			t.Fatal(e)
		}
	}
	const query = "chat/context"
	inspect := func(params M) M {
		t.Helper()
		if params["request"] == nil {
			params["request"] = M{"model": "local"}
		}
		return agentAPI(t, s, "POST", query, params, 200)
	}
	preview := inspect(M{"thread": thread, "project": "different"})
	if strings.Contains(encode(preview), "private_") || !strings.Contains(str(preview, "prompt"), "project_detail") {
		t.Fatal(preview)
	}
	if preview = inspect(M{"project": id}); strings.Contains(encode(preview), "private_") ||
		!strings.Contains(str(preview, "prompt"), "project_detail") {
		t.Fatal(preview)
	}
	if external := inspect(M{"thread": thread, "request": M{"external_model": "demo"}}); strings.Contains(
		encode(external),
		"project_detail",
	) ||
		obj(external["memory"])["local_only"] != true {
		t.Fatal(external)
	}
	if small := inspect(M{"thread": thread, "window": 6}); num(obj(small["memory"]), "omitted") != 1 ||
		str(small, "prompt") != "" {
		t.Fatal(small)
	}
	for _, block := range []M{{"thread": thread, "paused": true}, {"thread": thread, "temporary": true}, {"thread": "stale"}, {"project": "stale"}} {
		if data := encode(inspect(block)); strings.Contains(data, "project_detail") ||
			strings.Contains(data, "private_") {
			t.Fatal(data)
		}
	}
	fact := func(uid, body string) string {
		if e := putMessage(s.db, M{"id": uid, "threadId": thread, "role": "user", "content": []M{{"type": "text", "text": "Remember: " + body}}, "createdAt": 2}); e != nil {
			t.Fatal(e)
		}
		return s.rememberRequest(thread, uid)
	}
	one := fact("sameprefix1", "one")
	two := fact("sameprefix2", "two")
	if one == "" || two == "" || one == two || s.chatMemory(thread, "", false, false, false, -1).SavedHere != 2 {
		t.Fatal("saved origin")
	}
	agentAPI(t, s, "PUT", "settings/learned-memory?project_id="+id, M{"key": two, "value": "edited", "revision": 2}, 200)
	if plan := s.chatMemory(thread, "", false, false, false, -1); plan.SavedHere != 1 {
		t.Fatal(plan)
	}
	if _, e = s.db.Exec("UPDATE chat_projects SET memory_mode='off' WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	if txt := s.chatInstructions(thread, false); txt != "" || fact("third", "no") != "" {
		t.Fatal("project opted out", txt)
	}
	if _, e = s.db.Exec("UPDATE chat_projects SET memory_mode='default' WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	if txt := s.chatInstructions(thread, false); strings.Count(txt, "private_") != 3 ||
		!strings.Contains(txt, "project_detail") {
		t.Fatal(txt)
	}
}

func TestContextPreferenceScope(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	root := "chat/threads/" + id
	agentAPI(t, s, "PATCH", root, M{"settingsPatch": M{"systemPrompt": "keep"}}, 200)
	model := "local\x00Q4"
	patch := M{
		"thread":         id,
		"scope":          "model",
		"model":          model,
		"autoCompact":    true,
		"compactPercent": 74,
		"memoryDisabled": true,
		"systemPrompt":   "replace",
	}
	save := func(want int) { t.Helper(); agentAPI(t, s, "PUT", "chat/context", patch, want) }
	get := func() M { return obj(agentAPI(t, s, "GET", root, nil, 200)["settings"]) }
	saved := func() M {
		return obj(obj(obj(agentAPI(t, s, "GET", "chat/settings", nil, 200)["settings"])["compactByModel"])[model])
	}
	save(200)
	if cfg := get(); cfg["memoryDisabled"] != true || cfg["systemPrompt"] != "keep" || num(cfg, "compactPercent") != 74 {
		t.Fatal(cfg)
	}
	if cfg := saved(); len(cfg) != 2 || cfg["autoCompact"] != true || num(cfg, "compactPercent") != 74 {
		t.Fatal(cfg)
	}
	patch["memoryDisabled"] = false
	patch["model"] = "__proto__"
	save(400)
	if get()["memoryDisabled"] != true {
		t.Fatal("partial patch")
	}
	patch["model"] = model
	for _, bad := range []any{true, "55", 39, 60.5, 99} {
		patch["compactPercent"] = bad
		save(400)
	}
	patch["compactPercent"] = 55
	patch["scope"] = "thread"
	save(200)
	if get()["memoryDisabled"] != false || num(saved(), "compactPercent") != 74 {
		t.Fatal("wrong scope")
	}
	patch["scope"] = "inherit"
	save(200)
	if len(saved()) != 0 {
		t.Fatal("not cleared")
	}
	agentAPI(t, s, "PUT", "chat/settings", M{"compactByModel": M{model: M{"autoCompact": "yes"}}}, 400)
}

func TestGlobalChatPrompt(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	const cfg = "settings/chat-system"
	agentAPI(t, s, "PUT", cfg, M{"enabled": true, "text": strings.Repeat("x", 32769)}, 400)
	agentAPI(t, s, "PUT", cfg, M{"enabled": true, "text": "all chats"}, 200)
	agentAPI(t, s, "PUT", "settings/chat-memory", M{"enabled": true, "text": "private-memory"}, 200)
	preview := func(external bool, temporary bool) string {
		query := M{"model": "fixture", "messages": []M{{"role": "system", "content": "model-prompt"}}}
		if external {
			query["provider_id"] = "connection"
		}
		result := agentAPI(
			t,
			s,
			"POST",
			"chat/context",
			M{"thread": thread, "request": query, "temporary": temporary},
			200,
		)
		return str(result, "prompt")
	}
	if v := preview(false, false); !strings.HasPrefix(v, "all chats") || !strings.Contains(v, "private-memory") ||
		!strings.HasSuffix(v, "model-prompt") {
		t.Fatal(v)
	}
	if v := preview(false, true); !strings.HasPrefix(v, "all chats") || strings.Contains(v, "private-memory") {
		t.Fatal(v)
	}
	if v := preview(true, false); v != "model-prompt" {
		t.Fatal(v)
	}
	agentAPI(t, s, "PUT", cfg, M{"enabled": true, "share_external": true, "text": "all chats"}, 200)
	if v := preview(true, false); !strings.HasPrefix(v, "all chats") || strings.Contains(v, "private-memory") {
		t.Fatal(v)
	}
	received := make(chan M, 4)
	serverHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var body M
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		received <- body
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer serverHTTP.Close()
	s.mu.Lock()
	s.models = []*server{{id: "fixture", alias: "fixture", ctx: 4096, base: serverHTTP.URL}}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() }()
	test := func(use, remember bool) string {
		t.Helper()
		req := M{
			"use_chat_settings": use,
			"use_chat_memory":   remember,
			"context_window":    4096,
			"thread_id":         thread,
			"model":             "fixture",
			"messages": []M{
				{"role": "system", "content": "model-prompt"},
				{"role": "user", "content": "question"},
			},
		}
		agentAPI(t, s, "POST", "inference/chat/completions", req, 200)
		body := <-received
		if body["context_window"] != nil || body["use_chat_settings"] != nil || body["use_chat_memory"] != nil {
			t.Fatal(body)
		}
		return str(obj(list(body["messages"])[0]), "content")
	}
	if v := test(false, false); v != "model-prompt" {
		t.Fatal(v)
	}
	if v := test(true, false); v != "all chats\nmodel-prompt" {
		t.Fatal(v)
	}
	if v := test(true, true); v != "all chats\nprivate-memory\nmodel-prompt" {
		t.Fatal(v)
	}
	agentAPI(t, s, "PATCH", "chat/threads/"+thread, M{"settingsPatch": M{"memoryDisabled": true}}, 200)
	if v := test(true, true); v != "all chats\nmodel-prompt" {
		t.Fatal(v)
	}
}
