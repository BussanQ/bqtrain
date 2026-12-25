package native

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func agentAPI(t *testing.T, s *Service, method, path string, m M, want int) M {
	t.Helper()
	req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(encode(m)))
	if m == nil {
		req.Body = http.NoBody
	}
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if !s.Handle(w, req, nil, 0) || w.Code != want {
		t.Fatalf("%s %s %d %s", method, path, w.Code, w.Body)
	}
	var out M
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func agentUpload(t *testing.T, s *Service, scope, filename, text string, want int) M {
	t.Helper()
	var b bytes.Buffer
	form := multipart.NewWriter(&b)
	file, e := form.CreateFormFile("file", filename)
	if e != nil {
		t.Fatal(e)
	}
	io.WriteString(file, text)
	form.Close()
	r := httptest.NewRequest("POST", "/api/rag/"+scope+"/documents", &b)
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	if !s.Handle(w, r, nil, 0) || w.Code != want {
		t.Fatal(w.Code, w.Body.String())
	}
	var out M
	json.Unmarshal(w.Body.Bytes(), &out)
	return out
}
func TestAgentKnowledge(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		s, e := New(t.Context(), root, studio.Config{Tools: true}, func(string) {})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	book := agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "test"}, 200)
	id := str(book, "id")
	scope := "knowledge-bases/" + id
	agentUpload(t, s, scope, "one.md", "locomotive steam track", 200)
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	w, _ := z.Create("word/document.xml")
	io.WriteString(w, "<document><p><t>steam track railway</t></p></document>")
	z.Close()
	agentUpload(t, s, scope, "two.docx", b.String(), 200)
	agentUpload(t, s, scope, "bad.docx", "invalid", 400)
	s.Close()
	s = open()
	defer s.Close()
	search := M{"query": "locomotive", "kb_id": id, "mode": "dense"}
	hits, e := s.retrieve(t.Context(), search, 10000)
	if e != nil || len(hits) != 2 || hits[0]["filename"] != "one.md" || hits[1]["filename"] != "two.docx" || hits[1]["citationId"] != 2 {
		t.Fatal("distributional search", hits, e)
	}
	search["mode"] = "lexical"
	if v, _ := s.retrieve(t.Context(), search, 10000); len(v) != 1 {
		t.Fatal(v)
	}
	doc := agentUpload(t, s, scope, "one.md", strings.Repeat("月光火车", 400), 200)
	if num(doc, "numChunks") < 2 {
		t.Fatal(doc)
	}
	if v, _ := s.retrieve(t.Context(), search, 10000); len(v) != 0 {
		t.Fatal("old chunk still searchable")
	}
	v, e := s.retrieve(t.Context(), M{"query": "火车", "kb_id": id}, 480)
	if len(v) == 0 || len(encode(v)) > 482 || e != nil {
		t.Fatal(v, e)
	}
	agentAPI(t, s, "DELETE", "rag/documents/"+str(doc, "id"), nil, 200)
	agentAPI(t, s, "DELETE", "rag/"+scope, nil, 200)
	for _, table := range []string{"bq_documents", "bq_terms", "bq_chunks", "bq_books"} {
		var n int
		if e = s.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n); e != nil || n != 0 {
			t.Fatal(table, n, e)
		}
	}
	if _, e = s.retrieve(t.Context(), search, 1000); e == nil {
		t.Fatal("deleted scope accepted")
	}
}

func mcpResult(m M) M {
	result := M{"protocolVersion": mcpVersion, "capabilities": M{"tools": M{}}}
	switch m["method"] {
	case "tools/list":
		result = M{"tools": []M{{"name": "read", "inputSchema": M{"type": "object", "required": []string{"query"}, "properties": M{"query": M{"type": "string", "enum": []string{"steam"}}}}}}}
	case "tools/call":
		result = M{"content": []M{{"type": "text", "text": "synthetic-reply"}}}
	}
	return M{"jsonrpc": "2.0", "id": m["id"], "result": result}
}
func TestAgentStdioHelper(t *testing.T) {
	if os.Getenv("BQ_SYNTHETIC_MCP") != "1" {
		t.Skip("helper")
	}
	if os.Getenv("BQ_SECRET_PARENT") != "" {
		os.Exit(2)
	}
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		var m M
		if json.Unmarshal(in.Bytes(), &m) != nil {
			os.Exit(3)
		}
		if m["id"] != nil {
			fmt.Println(encode(mcpResult(m)))
		}
	}
	os.Exit(0)
}
func TestAgentStdio(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	t.Setenv("BQ_SECRET_PARENT", "not-inherited")
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	const base = "mcp/servers/"
	agentAPI(t, s, "POST", base+"stdio/encode", M{"command": "relative", "arguments": []string{}}, 400)
	spec := agentAPI(t, s, "POST", base+"stdio/encode", M{"command": exe, "arguments": []string{"-test.run=^TestAgentStdioHelper$"}}, 200)
	if agentAPI(t, s, "POST", base+"stdio/decode", spec, 200)["command"] != exe {
		t.Fatal("command changed")
	}
	server := agentAPI(t, s, "POST", base, M{"display_name": "stdio", "is_enabled": true, "url": spec["url"], "headers": M{"BQ_SYNTHETIC_MCP": "1"}}, 200)
	id := str(server, "id")
	if agentAPI(t, s, "POST", base+id+"/refresh", M{}, 200)["tool_count"] != float64(1) {
		t.Fatal("missing schema")
	}
	req := M{"mcp_enabled": true, "mcp_server_ids": []any{id}}
	specs, e := desktopTools(s.db, req, false)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, tool := range specs {
		result, _, e := s.invoke(ctx, tool, M{"query": "steam"}, nil, 500)
		if e != nil || !strings.Contains(result, "synthetic-reply") {
			t.Fatal(e, result)
		}
	}
}

func toolModel(t *testing.T) *server {
	t.Helper()
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		if json.NewDecoder(r.Body).Decode(&m) != nil || len(list(m["tools"])) == 0 || m["native_tools"] != nil {
			t.Error("model input")
			return
		}
		messages := list(m["messages"])
		last := obj(messages[len(messages)-1])
		w.Header().Set("Content-Type", "text/event-stream")
		emit := func(d M, finish string) {
			fmt.Fprintf(w, "data: %s\n\n", encode(M{"choices": []M{{"delta": d, "finish_reason": finish}}}))
		}
		if last["role"] == "tool" {
			if last["tool_call_id"] != "safe-id" {
				t.Error("pair mismatch")
			}
			emit(M{"content": "done"}, "stop")
		} else {
			name := obj(obj(list(m["tools"])[0])["function"])["name"]
			if last["content"] == "unknown" {
				name = "terminal"
			}
			emit(M{"tool_calls": []M{{"index": 0, "id": "safe-id", "function": M{"name": name, "arguments": "{\"query\":"}}}}, "")
			rest := "\"steam\"}"
			if last["content"] == "invalid" {
				rest = "42}"
			}
			emit(M{"tool_calls": []M{{"index": 0, "function": M{"arguments": rest}}}}, "tool_calls")
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	t.Cleanup(mock.Close)
	return &server{base: mock.URL, id: "test.gguf", alias: "test", ctx: 8192, tools: true}
}
func TestAgentApproval(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var active atomic.Bool
	active.Store(true)
	s.OwnerActive = active.Load
	var calls, closed atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer only-fixture" {
			t.Error("missing auth")
		}
		if r.Method == "DELETE" {
			closed.Add(1)
			return
		}
		var m M
		json.NewDecoder(r.Body).Decode(&m)
		if m["method"] == "initialize" {
			w.Header().Set("Mcp-Session-Id", "session")
		} else if r.Header.Get("Mcp-Session-Id") != "session" {
			t.Error("missing session")
		}
		if m["method"] == "tools/call" {
			calls.Add(1)
		}
		if m["id"] == nil {
			w.WriteHeader(202)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "event: message\ndata: %s\n\n", encode(mcpResult(m)))
	}))
	defer mock.Close()
	const base = "mcp/servers/"
	for _, raw := range []string{"http://untrusted.invalid", "https://user:pass@invalid.invalid", mock.URL + "?key=unsafe"} {
		agentAPI(t, s, "POST", base, M{"url": raw, "display_name": "bad"}, 400)
	}
	cfg := agentAPI(t, s, "POST", base, M{"url": mock.URL, "display_name": "sample", "is_enabled": true, "headers": M{"Authorization": "Bearer only-fixture"}}, 200)
	id := str(cfg, "id")
	var stored string
	s.db.QueryRow("SELECT config FROM bq_connectors WHERE id=?", id).Scan(&stored)
	if strings.Contains(encode(cfg)+stored, "only-fixture") {
		t.Fatal("reflected secret")
	}
	agentAPI(t, s, "POST", base+id+"/refresh", M{}, 200)
	srv := toolModel(t)
	for _, action := range []string{"unknown", "invalid", "deny", "allow", "revoke", "owner", "cancel", "timeout"} {
		ctx, cancel := context.WithCancel(t.Context())
		req := M{"session_id": "thread", "stream": true, "mcp_enabled": true, "mcp_server_ids": []any{id}, "messages": []any{M{"role": "user", "content": action}}, "tool_call_timeout": 1}
		if _, e := desktopTools(s.db, req, true); e == nil {
			t.Fatal("implicit background grant")
		}
		var cards []M
		msg, _, err := s.agentLoop(ctx, srv, req, nil, func(chunk M) error {
			recordTool(&cards, chunk)
			if chunk["type"] != "tool_start" {
				return nil
			}
			confirm := M{"session_id": "other", "approval_id": chunk["approval_id"], "decision": action}
			endpoint := "inference/tool-confirm"
			agentAPI(t, s, "POST", endpoint, confirm, 400)
			confirm["session_id"] = "thread"
			if agentAPI(t, s, "POST", "inference/tool-approval-status", confirm, 200)["pending"] != true {
				t.Fatal("missing pending")
			}
			switch action {
			case "owner":
				active.Store(false)
				confirm["decision"] = "allow"
				agentAPI(t, s, "POST", endpoint, confirm, 400)
				cancel()
			case "revoke":
				agentAPI(t, s, "PUT", base+id, M{"is_enabled": false}, 200)
			case "cancel":
				cancel()
			case "timeout":
			default:
				agentAPI(t, s, "POST", endpoint, confirm, 200)
				agentAPI(t, s, "POST", endpoint, confirm, 400)
			}
			return nil
		})
		cancel()
		active.Store(true)
		if action == "revoke" {
			agentAPI(t, s, "PUT", base+id, M{"is_enabled": true}, 200)
		}
		switch action {
		case "allow", "deny":
			if err != nil || msg["content"] != "done" || len(cards) != 1 || cards[0]["pending"] != false {
				t.Fatal(action, msg, err, cards)
			}
			if action == "deny" && cards[0]["approvalOutcome"] != "denied" {
				t.Fatal(cards)
			}
		default:
			if err == nil {
				t.Fatal("expected refusal", action)
			}
		}
	}
	if calls.Load() != 1 || closed.Load() != 2 {
		t.Fatal("unexpected invocation/session count", calls.Load(), closed.Load())
	}
	active.Store(false)
	agentAPI(t, s, "GET", base, nil, 400)
	agentAPI(t, s, "GET", "rag/knowledge-bases", nil, 400)
}
func TestAgentTask(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	srv := toolModel(t)
	s.models = []*server{srv}
	s.StartScheduler(func() (bool, string) { return true, "" })
	id := str(agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "task"}, 200), "id")
	agentUpload(t, s, "knowledge-bases/"+id, "source.txt", "steam rail", 200)
	create := M{"nativeTools": true, "tools": []string{"search_knowledge_base"}, "knowledgeId": id, "model": "test.gguf", "title": "search", "prompt": "steam", "enabled": false, "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}
	task := taskAPI(t, s, "POST", "", create, 201)
	path := "/" + str(task, "id")
	if task["blockedReason"] == nil || task["requiresStudio"] != false {
		t.Fatal(task)
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	task = taskAPI(t, s, "PATCH", path, M{"authorizeTools": true}, 200)
	if task["blockedReason"] != nil {
		t.Fatal(task)
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 202)
	deadline := time.Now().Add(5 * time.Second)
	for {
		run := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"])
		if run["status"] == "succeeded" {
			var content string
			if e := s.db.QueryRow("SELECT content_json FROM chat_messages WHERE thread_id=? AND role='assistant'", run["threadId"]).Scan(&content); e != nil || !strings.Contains(content, "source.txt") || !strings.Contains(content, "sources") {
				t.Fatal(e, content)
			}
			break
		}
		if run["status"] == "failed" || time.Now().After(deadline) {
			t.Fatal(run)
		}
		time.Sleep(10 * time.Millisecond)
	}
	taskAPI(t, s, "PATCH", path, M{"prompt": "changed"}, 200)
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	taskAPI(t, s, "PATCH", path, M{"authorizeTools": true, "sandboxLevel": "low"}, 422)
	taskAPI(t, s, "PATCH", path, M{"authorizeTools": true, "tools": []string{"code"}}, 422)
}

func TestAgentTaskMCP(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		json.NewDecoder(r.Body).Decode(&m)
		if m["method"] == "tools/call" {
			calls.Add(1)
		}
		json.NewEncoder(w).Encode(mcpResult(m))
	}))
	defer mock.Close()
	const base = "mcp/servers/"
	config := agentAPI(t, s, "POST", base, M{"display_name": "fixture", "is_enabled": true, "url": mock.URL}, 200)
	id := str(config, "id")
	agentAPI(t, s, "POST", base+id+"/refresh", M{}, 200)
	s.models = []*server{toolModel(t)}
	s.StartScheduler(func() (bool, string) { return true, "" })
	payload := M{"nativeTools": true, "authorizeTools": true, "mcpServerIds": []string{id}, "title": "test", "prompt": "steam", "model": "test.gguf", "enabled": false, "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}
	taskAPI(t, s, "POST", "", payload, 422)
	agentAPI(t, s, "PUT", base+id, M{"tool_permissions": M{"read": "allow"}}, 200)
	task := taskAPI(t, s, "POST", "", payload, 201)
	path := "/" + str(task, "id")
	taskAPI(t, s, "POST", path+"/run", M{}, 202)
	deadline := time.Now().Add(5 * time.Second)
	for {
		run := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"])
		if run["status"] == "succeeded" {
			break
		}
		if run["status"] == "failed" || time.Now().After(deadline) {
			t.Fatal(run)
		}
		time.Sleep(10 * time.Millisecond)
	}
	agentAPI(t, s, "PUT", base+id, M{"tool_permissions": M{"read": "ask"}}, 200)
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	agentAPI(t, s, "PUT", base+id, M{"tool_permissions": M{"read": "allow"}}, 200)
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	if calls.Load() != 1 {
		t.Fatal("unauthorized invocation")
	}
}
func TestAgentTaskSearchCancel(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	entered, stopped := make(chan struct{}), make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "steam" || r.Header.Get("Authorization") != "Bearer fixture-only" {
			t.Error("wrong query or credential")
		}
		close(entered)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-time.After(8 * time.Second):
		}
	}))
	defer mock.Close()
	cfg := agentAPI(t, s, "PUT", "settings/web-search", M{"url": mock.URL, "is_enabled": true, "key": "fixture-only"}, 200)
	if cfg["has_key"] != true || strings.Contains(encode(cfg), "fixture-only") {
		t.Fatal("credential exposure")
	}
	s.models = []*server{toolModel(t)}
	s.StartScheduler(func() (bool, string) { return true, "" })
	task := taskAPI(t, s, "POST", "", M{"nativeTools": true, "authorizeTools": true, "tools": []string{"web_search"}, "model": "test.gguf", "title": "test", "prompt": "steam", "enabled": false, "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}, 201)
	path := "/" + str(task, "id")
	taskAPI(t, s, "POST", path+"/run", M{}, 202)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("search not started")
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 409)
	// An unrelated connector edit must not abort this task.
	agentAPI(t, s, "POST", "mcp/servers/", M{"url": mock.URL, "display_name": "other"}, 200)
	taskAPI(t, s, "POST", path+"/cancel", M{}, 200)
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("upstream not cancelled")
	}
	if run := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"]); run["errorCode"] != "cancelled" {
		t.Fatal(run)
	}
	cfg = agentAPI(t, s, "PUT", "settings/web-search", M{"url": mock.URL + "/changed", "is_enabled": true}, 200)
	if cfg["has_key"] != false {
		t.Fatal("old credentials reused")
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
}

func TestAgentLegacySSE(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	replies := make(chan M, 4)
	closed := make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sse":
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "event: endpoint\ndata: /messages?session=synthetic\n\n")
			w.(http.Flusher).Flush()
			defer close(closed)
			for {
				select {
				case <-r.Context().Done():
					return
				case v := <-replies:
					fmt.Fprintf(w, "event: message\ndata: %s\n\n", encode(v))
					w.(http.Flusher).Flush()
				}
			}
		case "/messages":
			if r.URL.Query().Get("session") != "synthetic" {
				t.Error("wrong session")
			}
			var m M
			json.NewDecoder(r.Body).Decode(&m)
			if m["id"] != nil {
				replies <- mcpResult(m)
			}
			w.WriteHeader(202)
		case "/bad":
			io.WriteString(w, "event: endpoint\ndata: https://example.invalid/messages\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	cfg := M{"url": mock.URL + "/sse", "legacy_sse": true}
	agentAPI(t, s, "POST", "mcp/servers/test", cfg, 200)
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("SSE session leaked")
	}
	cfg["url"] = mock.URL + "/bad"
	agentAPI(t, s, "POST", "mcp/servers/test", cfg, 400)
}

func TestAgentPolicy(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	const base = "mcp/servers/"
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		json.NewDecoder(r.Body).Decode(&m)
		json.NewEncoder(w).Encode(mcpResult(m))
	}))
	defer mock.Close()
	cfg := agentAPI(t, s, "POST", base, M{"display_name": "fixture", "is_enabled": true, "url": mock.URL, "allowed_tools": []string{}}, 200)
	id := str(cfg, "id")
	agentAPI(t, s, "POST", base+id+"/refresh", M{}, 200)
	agentAPI(t, s, "PUT", base+id, M{"tool_permissions": M{"read": "allow"}}, 200)
	m := M{"stream": true, "mcp_enabled": true, "mcp_server_ids": []any{id}}
	if _, e := desktopTools(s.db, m, false); e == nil {
		t.Fatal("empty allowlist ignored")
	}
	agentAPI(t, s, "PUT", base+id, M{"tool_permissions": M{}, "disabled_tools": []string{}}, 200)
	if _, e := desktopTools(s.db, m, false); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "PUT", base+id, M{"if_updated_at": cfg["updated_at"], "disabled_tools": []string{}}, 400)
	agentAPI(t, s, "PUT", base+id, M{"disabled_tools": []string{"read"}}, 200)
	if _, e := desktopTools(s.db, m, true); e == nil {
		t.Fatal("disabled tool available")
	}
	emit := func(M) error { t.Fatal("unexpected event"); return nil }
	for _, bad := range []M{{"bypass_permissions": true}, {"permission_mode": "full"}, {"sandbox_level": "low"}, {"disable_sandbox": true}, {"enabled_tools": []any{"terminal"}}} {
		bad["stream"] = true
		if _, _, e := s.agentLoop(t.Context(), &server{tools: true}, bad, nil, emit); e != noAccess {
			t.Fatal(e)
		}
	}
	if _, _, e := s.agentLoop(t.Context(), &server{}, m, nil, emit); e != unsupportedTools {
		t.Fatal(e)
	}
	if _, _, e := s.agentLoop(t.Context(), &server{external: &connection{config: M{"api_type": "chat_completions"}}}, m, nil, emit); e == nil || !strings.Contains(e.Error(), "外部") {
		t.Fatal("missing consent")
	}
	agentAPI(t, s, "POST", "mcp/servers/"+id+"/clear-data", M{}, 200)
	agentAPI(t, s, "DELETE", base+id, nil, 200)
	agentAPI(t, s, "GET", base+id, nil, 400)
}

func TestAgentOwnerIsolation(t *testing.T) {
	s := testService(t)
	s.scheduler = &taskScheduler{service: s, wake: make(chan struct{}, 1)}
	if e := s.scheduler.ready(); e != nil {
		t.Fatal(e)
	}
	if _, e := s.db.Exec(`INSERT INTO scheduled_tasks(id,owner_subject,title,prompt,schedule_json,timezone,created_at,updated_at) VALUES('other','member','private task','private prompt','{}','UTC',0,0);
 INSERT INTO scheduled_task_runs(id,task_id,source,status,created_at,finished_at,error) VALUES('run','other','manual','failed',0,1,'private detail')`); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"", "/runs?since=0"} {
		if strings.Contains(encode(taskAPI(t, s, "GET", path, nil, 200)), "private") {
			t.Fatal("foreign task exposed")
		}
	}
	taskAPI(t, s, "GET", "/other", nil, 404)
	taskAPI(t, s, "PATCH", "/other", M{"nativeTools": false, "authorizeTools": false}, 404)
	taskAPI(t, s, "POST", "/other/run", M{}, 404)
	taskAPI(t, s, "DELETE", "/other", nil, 404)
}

func TestAgentResponses(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body M
		json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/responses" || body["store"] != false || num(body, "max_output_tokens") != 64 || obj(list(body["tools"])[0])["name"] != "search_knowledge_base" {
			t.Error("unexpected response request")
		}
		inputs := list(body["input"])
		if len(inputs) == 1 {
			io.WriteString(w, `{"status":"completed","output":[{"type":"function_call","call_id":"id","name":"search_knowledge_base","arguments":"{\"query\":\"steam\"}"}]}`)
			return
		}
		if len(inputs) != 3 || obj(inputs[1])["type"] != "function_call" || obj(inputs[2])["type"] != "function_call_output" || obj(inputs[2])["call_id"] != "id" || !strings.Contains(str(obj(inputs[2]), "output"), "source.md") {
			t.Error("tool output not paired")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"done\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"output_tokens\":1}}}\n\n")
	}))
	defer mock.Close()
	p := agentAPI(t, s, "POST", "providers/", M{"provider_type": "custom", "api_type": "responses", "base_url": mock.URL, "display_name": "fixture", "max_output_tokens": 64}, 200)
	srv, e := s.externalServer(str(p, "id"), "sample")
	if e != nil {
		t.Fatal(e)
	}
	id := str(agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "test"}, 200), "id")
	agentUpload(t, s, "knowledge-bases/"+id, "source.md", "steam engine", 200)
	m := M{"stream": true, "enabled_tools": []any{"search_knowledge_base"}, "rag_scope": M{"kb_id": id}, "session_id": "thread", "share_tool_results": true, "messages": []any{M{"role": "user", "content": "steam"}}}
	msg, usage, e := s.agentLoop(t.Context(), srv, m, nil, func(chunk M) error {
		if chunk["type"] == "tool_start" {
			agentAPI(t, s, "POST", "inference/tool-confirm", M{"session_id": "thread", "approval_id": chunk["approval_id"], "decision": "allow"}, 200)
		}
		return nil
	})
	if e != nil || msg["content"] != "done" || num(usage, "completion_tokens") != 1 {
		t.Fatal(msg, usage, e)
	}
}

func TestAgentTaskEditGrant(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	s.scheduler = &taskScheduler{service: s, wake: make(chan struct{}, 1)}
	book := str(agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "Book"}, 200), "id")
	original := taskAPI(t, s, "POST", "", M{
		"nativeTools": true, "authorizeTools": true, "tools": []string{"search_knowledge_base"}, "knowledgeId": book,
		"model": "fixture.gguf", "title": "Original", "prompt": "q", "enabled": false,
		"timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 3},
	}, 201)
	path := "/" + str(original, "id")
	// Full access must never send a native grant to the Studio editor,
	// even if the previous client did not provide the nativeTools flag.
	fullAccess := func(native bool) {
		req := httptest.NewRequest("PATCH", "/api/scheduled-tasks"+path, strings.NewReader(`{"access":"full"}`))
		rec := httptest.NewRecorder()
		handled := s.Handle(rec, req, &studio.Client{}, 1)
		if handled != native || handled && rec.Code != 403 {
			t.Fatal("incorrect Studio delegation", native, handled, rec.Code)
		}
	}
	fullAccess(true)
	taskAPI(t, s, "PATCH", path, M{"title": "Renamed"}, 200)
	if err := s.validTaskGrant(original); err != nil {
		t.Fatal(err)
	}
	// An old editor's full save omitted nativeTools and authorizeTools.
	taskAPI(t, s, "PATCH", path, M{"tools": original["tools"], "mcpServerIds": []string{"studio-only"}}, 200)
	revoked := taskAPI(t, s, "GET", path, nil, 200)
	if revoked["toolGrant"] != "" || revoked["blockedReason"] == nil || len(list(revoked["mcpServerIds"])) != 0 || s.validTaskGrant(original) == nil {
		t.Fatal(revoked)
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	taskAPI(t, s, "PATCH", path, M{"authorizeTools": true, "mcpServerIds": []string{"studio-only"}}, 422)
	updated := taskAPI(t, s, "PATCH", path, M{"schedule": M{"kind": "hourly", "hours": 6}, "authorizeTools": true}, 200)
	if s.validTaskGrant(updated) != nil || s.validTaskGrant(original) == nil {
		t.Fatal(updated)
	}
	taskAPI(t, s, "PATCH", path, M{"authorizeTools": false}, 200)
	if s.validTaskGrant(updated) == nil {
		t.Fatal("revoked grant is still valid")
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	authorized := taskAPI(t, s, "PATCH", path, M{"authorizeTools": true}, 200)
	taskAPI(t, s, "PATCH", path, M{
		"nativeTools": false, "authorizeTools": true, "knowledgeId": "studio-only", "tools": []string{"web_search"},
		"mcpServerIds": []string{"studio-only"}, "skills": "*", "sandboxLevel": "low",
	}, 200)
	off := taskAPI(t, s, "GET", path, nil, 200)
	if s.validTaskGrant(authorized) == nil || off["nativeTools"] != false || off["toolGrant"] != "" || usesAgent(off) || taskUsesTools(off) || off["sandboxLevel"] != "high" || off["requiresStudio"] != false {
		t.Fatal(off)
	}
	fullAccess(false)
	taskAPI(t, s, "PATCH", path, M{"nativeTools": true, "knowledgeId": book, "tools": original["tools"]}, 200)
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
}

func TestAgentTaskResourcesOwner(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "Book", "description": "private"}, 200)
	agentAPI(t, s, "POST", "mcp/servers/", M{"display_name": "Connector", "url": "http://127.0.0.1:1/private"}, 200)
	const path = "/native-resources"
	res := taskAPI(t, s, "GET", path, nil, 200)
	for _, key := range []string{"knowledgeBases", "servers"} {
		items := list(res[key])
		if len(items) != 1 || len(obj(items[0])) != 2 || strings.Contains(encode(res), "private") {
			t.Fatal(res)
		}
	}
	taskAPI(t, s, "POST", path, M{}, 403)
	s.OwnerActive = func() bool { return false }
	taskAPI(t, s, "GET", path, nil, 403)
}
