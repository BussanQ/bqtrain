package native

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDesktopAPIKeys(t *testing.T) {
	s := testService(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(
			w,
			`{"choices":[{"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`,
		)
	}))
	defer upstream.Close()
	a, b := &server{
		base: upstream.URL,
		file: "/private/a.gguf", repo: "Team/alpha",
		alias: "child",
		id:    "a",
	}, &server{
		base:  upstream.URL,
		file:  "/private/b.gguf",
		alias: "other",
		id:    "b",
	}
	s.mu.Lock()
	s.models = []*server{a, b}
	s.mu.Unlock()
	session, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	root := "auth/api-keys"
	view := agentAPI(t, s, "GET", root, nil, 200)
	if len(list(view["models"])) != 2 {
		t.Fatal(view)
	}
	key := agentAPI(
		t,
		s,
		"POST",
		root,
		M{"access": "inference", "name": "client", "models": []string{a.publicID()}, "expires_in_days": 7},
		200,
	)
	secret := str(key, "key")
	path := fmt.Sprintf("%s/%d", root, num(key, "id"))
	if secret == "" || strings.Contains(encode(agentAPI(t, s, "GET", root, nil, 200)), secret) {
		t.Fatal("secret revealed")
	}
	call := func(token, model string, want int) M {
		t.Helper()
		method, endpoint, text := "GET", "/models", ""
		if model != "" {
			method, endpoint, text = "POST", "/chat/completions", encode(
				M{"model": model, "messages": []M{{"role": "user", "content": "sensitive-input"}}},
			)
		}
		req, e := http.NewRequestWithContext(t.Context(), method, str(view, "endpoint")+endpoint, strings.NewReader(text))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var value M
		if json.NewDecoder(res.Body).Decode(&value) != nil || res.StatusCode != want {
			t.Fatalf("%s %d %v", endpoint, res.StatusCode, value)
		}
		return value
	}
	call("wrong", "", 401)
	if len(list(call(session, "", 200)["data"])) != 2 {
		t.Fatal("session key scope")
	}
	allowed := list(call(secret, "", 200)["data"])
	if len(allowed) != 1 || obj(allowed[0])["id"] != a.publicID() {
		t.Fatal(allowed)
	}
	agentAPI(t, s, "POST", "settings/native-runtime", M{"action": "alias", "id": a.publicID(), "alias": "primary"}, 200)
	agentAPI(t, s, "POST", "settings/native-runtime", M{"action": "alias", "id": b.publicID(), "alias": "primary"}, 400)
	agentAPI(t, s, "POST", "settings/native-runtime", M{"action": "alias", "id": b.publicID(), "alias": "other"}, 200)
	if name := obj(list(call(secret, "", 200)["data"])[0])["id"]; name != "primary" {
		t.Fatal(name)
	}
	call(secret, "other", 404)
	call(secret, b.publicID(), 404)
	call(secret, "primary", 200)
	monitor := agentAPI(t, s, "GET", "inference/monitor", nil, 200)
	if len(list(monitor["entries"])) != 1 || strings.Contains(encode(monitor), "sensitive-input") ||
		num(obj(list(monitor["entries"])[0]), "total_tokens") != 6 {
		t.Fatal(monitor)
	}
	agentAPI(t, s, "PATCH", path, M{"access": "inference", "name": "another"}, 200)
	call(secret, b.publicID(), 404)
	agentAPI(t, s, "PATCH", path, M{"access": "inference", "name": "another", "models": []string{b.publicID()}}, 200)
	call(secret, "primary", 404)
	call(secret, a.publicID(), 404)
	call(secret, b.publicID(), 200)
	agentAPI(t, s, "DELETE", path, nil, 200)
	call(secret, "", 401)
	account := agentAPI(t, s, "POST", "auth/accounts", M{"name": "demo", "models": []string{a.publicID()}}, 200)
	acct := "auth/accounts/" + str(account, "id")
	newKey := func(models []string) string {
		return str(
			agentAPI(
				t,
				s,
				"POST",
				root,
				M{"name": "member", "access": "inference", "member_id": account["id"], "models": models},
				200,
			),
			"key",
		)
	}
	first, second := newKey([]string{}), newKey([]string{b.publicID()})
	if n := len(list(call(first, "", 200)["data"])); n != 1 {
		t.Fatal(n)
	}
	if n := len(list(call(second, "", 200)["data"])); n != 0 {
		t.Fatal("disjoint allowlists expanded access")
	}
	agentAPI(t, s, "PATCH", acct, M{"models": []string{"team/*"}}, 200)
	call(first, "primary", 200)
	call(second, "primary", 404)
	agentAPI(t, s, "PATCH", acct, M{"models": []string{"Team/alpha"}}, 200)
	call(first, "primary", 200)
	agentAPI(t, s, "PATCH", acct, M{"models": []string{"Tea*/*"}}, 400)
	call(first, "other", 404)
	call(second, "primary", 404)
	call(second, "other", 404)
	agentAPI(t, s, "PATCH", acct, M{"active": false}, 200)
	call(first, "", 401)
	call(second, "", 401)
	agentAPI(t, s, "POST", root, M{"name": "disabled", "access": "inference", "member_id": account["id"]}, 400)
	agentAPI(t, s, "PATCH", acct, M{"active": true, "models": []string{b.publicID()}}, 200)
	call(second, "other", 200)
	call(first, "primary", 404)
	agentAPI(t, s, "DELETE", acct, nil, 200)
	call(first, "", 401)
	call(second, "", 401)
	if keys := agentAPI(t, s, "GET", root, nil, 200); len(list(keys["api_keys"])) != 0 {
		t.Fatal("deleting a member left its keys active")
	}
	agentAPI(t, s, "DELETE", "inference/monitor", nil, 200)
	if len(list(agentAPI(t, s, "GET", "inference/monitor", nil, 200)["entries"])) != 0 {
		t.Fatal("monitor not cleared")
	}
	agentAPI(t, s, "POST", root, M{"access": "inference", "name": "client", "models": "bad"}, 400)
	agentAPI(t, s, "POST", root, M{"access": "full", "name": "client"}, 400)
}

func TestDesktopWorkspace(t *testing.T) {
	s := testService(t)
	api := func(method, path string, m M) M { t.Helper(); return agentAPI(t, s, method, path, m, 200) }
	entry := M{"name": "example", "text": "test"}
	api("PUT", "prompts/entries/one", entry)
	agentAPI(t, s, "POST", "prompts/entries/bulk", M{"entries": []M{entry, {"name": ""}}}, 400)
	if len(list(api("GET", "prompts/entries", nil)["entries"])) != 1 {
		t.Fatal("partial write")
	}
	api("POST", "settings/translate-history", M{"entry": M{"id": "one", "source": "cat", "output": "猫"}})
	if len(list(api("GET", "settings/translate-history", nil)["entries"])) != 1 {
		t.Fatal("translation lost")
	}
	api("DELETE", "settings/translate-history/one", nil)
	assistant := api("POST", "characters/assistant-templates/editor", M{})
	ch := api("POST", "characters", M{"name": "青山", "firstMes": "你好", "description": "介绍"})
	id := str(ch, "id")
	scene := api("POST", "characters/chats", M{"characterIds": []string{id, str(assistant, "id")}})
	if len(list(scene["cast"])) != 2 || str(scene, "threadId") == "" {
		t.Fatal(scene)
	}
	history := api("GET", "characters/"+id+"/chats", nil)
	if len(list(history["chats"])) != 1 || num(obj(list(history["chats"])[0]), "messageCount") != 1 {
		t.Fatal(history)
	}
	backup := api("GET", "chat/export", nil)
	if len(list(backup["threads"])) != 1 || len(list(backup["messages"])) != 1 {
		t.Fatal(backup)
	}
	raw := func(method, path, kind string, body io.Reader) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/"+path, body)
		r.Header.Set("Content-Type", kind)
		if !s.Handle(w, r) || w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	png := raw("GET", "characters/"+id+"/export?format=png", "", nil)
	if !bytes.HasPrefix(png, []byte("\x89PNG")) {
		t.Fatal("invalid png")
	}
	imported := raw("POST", "characters/import", "image/png", bytes.NewReader(png))
	if !bytes.Contains(imported, []byte("青山")) {
		t.Fatal(string(imported))
	}
	pdf := raw(
		"POST",
		"chat-export/pdf",
		"application/json",
		strings.NewReader(encode(M{"title": "对话", "html": "<div>正文</div><img src='https://example.invalid/p.png'/>"})),
	)
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) || !bytes.Contains(pdf, []byte("%%EOF")) ||
		bytes.Contains(pdf, []byte("example.invalid")) {
		t.Fatal("pdf invalid")
	}
	api("PUT", "settings/chat-memory", M{"enabled": true, "text": "use examples"})
	api("PUT", "settings/learned-memory", M{"revision": 0, "enabled": true, "key": "name", "value": "test"})
	agentAPI(t, s, "PUT", "settings/learned-memory", M{"revision": 0, "clear": true}, 400)
	if text := s.chatInstructions("", false); !strings.Contains(text, "use examples") || !strings.Contains(text, "test") {
		t.Fatal(text)
	}
	api("POST", "skills", M{"name": "edit", "description": "edit text", "instructions": "check grammar"})
	req := M{"messages": []any{M{"role": "user", "content": "/edit words"}}}
	if text := s.skillInstructions(req); text != "check grammar" {
		t.Fatal(text)
	}
	api("PUT", "skills/edit/enabled", M{"enabled": false})
	if s.skillInstructions(req) != "" {
		t.Fatal("disabled skill active")
	}
}

func TestDesktopResearch(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	book := agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "test"}, 200)
	id := str(book, "id")
	agentUpload(t, s, "knowledge-bases/"+id, "locomotive.md", "steam engine locomotive runs on tracks", 200)
	if e := putThread(s.db, M{"id": "research", "title": "Question", "modelType": "base", "createdAt": now()}); e != nil {
		t.Fatal(e)
	}
	if e := putMessage(s.db, M{"threadId": "research", "id": "question", "role": "user", "content": []M{{"type": "text", "text": "steam"}}, "createdAt": now()}); e != nil {
		t.Fatal(e)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte("locomotive")) || !bytes.Contains(body, []byte(`"max_tokens":128`)) {
			t.Error(string(body))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"Steam engine. Source locomotive.md"}}]}`)
	}))
	defer upstream.Close()
	s.mu.Lock()
	s.models = []*server{{base: upstream.URL, id: "test", file: "/private/test.gguf", alias: "model", ctx: 8192}}
	s.mu.Unlock()
	root := "chat/research-runs"
	run := agentAPI(
		t,
		s,
		"POST",
		root,
		M{
			"threadId":           "research",
			"userMessageId":      "question",
			"assistantMessageId": "answer",
			"question":           "steam",
			"budgets":            M{"maxSteps": 3, "maxSources": 4},
			"ragScope":           M{"kb_id": id},
			"inferenceRequest":   M{"model": "test", "maxTokens": 128},
		},
		200,
	)
	path := root + "/" + str(run, "id")
	if run["status"] != "awaiting_approval" {
		t.Fatal(run)
	}
	agentAPI(t, s, "POST", path+"/approve", M{"planHash": "bad"}, 400)
	agentAPI(t, s, "POST", path+"/approve", M{"planHash": run["planHash"], "planRevision": run["planRevision"]}, 200)
	for deadline := time.Now().Add(5 * time.Second); ; {
		state := agentAPI(t, s, "GET", path, nil, 200)
		if state["status"] == "completed" && strings.Contains(str(state, "report"), "locomotive.md") {
			break
		}
		if state["status"] != "running" || time.Now().After(deadline) {
			t.Fatal(state)
		}
		time.Sleep(time.Millisecond * 20)
	}
}

func TestDesktopInferenceMCP(t *testing.T) {
	s := testService(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"hello"}}]}`)
	}))
	defer upstream.Close()
	srv := &server{base: upstream.URL, file: "/private/sample.gguf", alias: "child", id: "sample"}
	s.mu.Lock()
	s.models = []*server{srv}
	s.mu.Unlock()
	const endpoint = "settings/mcp-access"
	settings := M{"enabled": true, "tool_states": M{"list_models": true, "generate_text": true}}
	agentAPI(t, s, "PUT", endpoint, settings, 400)
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	url := "http://" + s.public.Addr + "/mcp"
	headers := M{"Authorization": "Bearer " + key}
	if _, e = openMCP(t.Context(), url, headers, false); e == nil {
		t.Fatal("enabled by default")
	}
	agentAPI(t, s, "PUT", endpoint, settings, 200)
	client, e := openMCP(t.Context(), url, headers, false)
	if e != nil {
		t.Fatal(e)
	}
	defer client.cleanup()
	if tools, e := client.discover(); e != nil || len(tools) != 2 {
		t.Fatal(tools, e)
	}
	if v, e := client.rpc("tools/call", M{"name": "generate_text", "arguments": M{"model": srv.publicID(), "prompt": "hello"}}, false); e != nil ||
		v["isError"] != false ||
		!strings.Contains(encode(v), "hello") {
		t.Fatal(v, e)
	}
	if _, e := client.rpc("tools/call", M{"name": "edit_file"}, false); e == nil {
		t.Fatal("desktop tool exposed")
	}
	limited := agentAPI(
		t,
		s,
		"POST",
		"auth/api-keys",
		M{"access": "inference", "name": "limited", "models": []string{"forbidden"}},
		200,
	)
	guest, e := openMCP(t.Context(), url, M{"Authorization": "Bearer " + str(limited, "key")}, false)
	if e != nil {
		t.Fatal(e)
	}
	defer guest.cleanup()
	if v, e := guest.rpc("tools/call", M{"name": "list_models"}, false); e != nil ||
		strings.Contains(encode(v), srv.publicID()) {
		t.Fatal(v, e)
	}
	if v, e := guest.rpc("tools/call", M{"name": "generate_text", "arguments": M{"model": srv.publicID(), "prompt": "hello"}}, false); e != nil ||
		v["isError"] != true {
		t.Fatal(v, e)
	}
	agentAPI(t, s, "PUT", endpoint, M{"enabled": false}, 200)
	if _, e := client.discover(); e == nil {
		t.Fatal("still active")
	}
}
