package native

import (
	"bytes"
	"context"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const importRoute = "settings/imports"
const firstHistory = `{"type":"session_meta","payload":{"id":"first","cwd":"/tmp/work/alpha"}}
{"type":"response_item","timestamp":"2026-12-01T00:00:00Z","payload":{"id":"u","role":"user","type":"message","content":"hello"}}
{"type":"response_item","timestamp":"2026-12-01T00:00:01Z","payload":{"id":"a","role":"assistant","type":"message","content":"private body"}}
`

const moreHistory = `{"type":"response_item","timestamp":"2026-12-01T00:00:02Z","payload":{"id":"b","role":"user","type":"message","content":"more"}}
`

func historyFixture(t *testing.T) (*Service, string, func(string, string)) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fixture")
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME"} {
		t.Setenv(key, dir)
	}
	s := testService(t)
	s.cfg.Tools = true
	write := func(file, data string) {
		t.Helper()
		path := filepath.Join(dir, file)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write("sessions/rollout-first.jsonl", firstHistory)
	return s, dir, write
}
func TestHistoryImportSync(t *testing.T) {
	s, dir, write := historyFixture(t)
	api := func(method, path string, m M) M { t.Helper(); return agentAPI(t, s, method, importRoute+path, m, 200) }
	write("AGENTS.md", "只使用合成数据")
	write("config.toml", `[mcp_servers.example]
url = "https://example.invalid/api"
http_headers = { Authorization = "Bearer test_private_credential" }
`)
	req := M{"source": "codex", "confirmed": true, "review_connectors": true}
	preview := api("POST", "/preview", req)
	idx := obj(preview["index"])
	if strings.Contains(encode(preview), "private") || len(list(idx["threads"])) != 1 || idx["root"] != dir ||
		len(list(preview["connectors"])) != 1 {
		t.Fatal(preview)
	}
	m := M{
		"source":            "codex",
		"confirmed":         true,
		"revision":          preview["revision"],
		"groups":            []any{obj(list(idx["projects"])[0])["id"]},
		"create_projects":   true,
		"sync":              true,
		"minutes":           15,
		"instructions":      true,
		"review_connectors": true,
		"connectors":        []any{obj(list(preview["connectors"])[0])["id"]},
	}
	if err := s.set("bq_chat-memory", M{"enabled": false, "text": "note"}); err != nil {
		t.Fatal(err)
	}
	out := api("POST", "/apply", m)
	for field, want := range map[string]int{"messages": 2, "projects": 1, "created": 1, "connectors": 1} {
		if num(out, field) != want {
			t.Fatal(out)
		}
	}
	memory := obj(s.get("bq_chat-memory", nil))
	if memory["enabled"] != false || memory["text"] != "note\n\n只使用合成数据" {
		t.Fatal(memory)
	}
	cfg, e := one(s.db, `SELECT config AS cfg_json FROM bq_connectors WHERE id LIKE 'bqm-%'`)
	if e != nil || obj(cfg["cfg"])["is_enabled"] != false || strings.Contains(encode(cfg), "test_private") {
		t.Fatal(e, cfg)
	}
	plans := api("GET", "", nil)
	if len(list(plans["plans"])) != 1 || strings.Contains(encode(plans), "private") ||
		strings.Contains(encode(plans), "只使用合成") {
		t.Fatal(plans)
	}
	id := obj(list(plans["plans"])[0])["id"]
	sync := func() M { t.Helper(); return api("POST", "/sync", M{"confirmed": true, "id": id}) }
	if n := sync(); num(n, "unchanged") != 1 || num(n, "messages") != 0 {
		t.Fatal(n)
	}
	thread, e := one(s.db, threads+" LIMIT 1")
	if e != nil || thread["projectId"] == nil {
		t.Fatal(thread, e)
	}
	project, e := one(s.db, "SELECT working_folder,root_path FROM chat_projects WHERE id=?", thread["projectId"])
	if e != nil || project["working_folder"] != nil || !strings.HasPrefix(str(project, "root_path"), s.root) {
		t.Fatal(e, project)
	}
	_, e = s.db.Exec(
		`UPDATE chat_threads SET title='my title',archived=1; UPDATE chat_messages SET content_json='[{"type":"text","text":"local edit"}]' WHERE role='user'`,
	)
	if e != nil {
		t.Fatal(e)
	}
	write("AGENTS.md", "new instructions")
	write("config.toml", `[mcp_servers.new]
url="https://example.invalid/other"`)
	write("sessions/rollout-first.jsonl", firstHistory+moreHistory)
	write("sessions/rollout-second.jsonl", strings.ReplaceAll(firstHistory, "first", "second"))
	write("sessions/rollout-third.jsonl", strings.NewReplacer("first", "third", "alpha", "beta").Replace(firstHistory))
	if n := sync(); num(n, "messages") != 3 || num(n, "updated") != 1 || num(n, "created") != 1 ||
		num(n, "projects") != 0 {
		t.Fatal(n)
	}
	if obj(s.get("bq_chat-memory", nil))["text"] != memory["text"] {
		t.Fatal("unexpected instruction synchronization")
	}
	if count, _ := one(s.db, `SELECT count(*) AS n FROM bq_connectors WHERE id LIKE 'bqm-%'`); num(count, "n") != 1 {
		t.Fatal(count)
	}
	thread, e = one(s.db, threads+" WHERE id=?", thread["id"])
	if e != nil || thread["title"] != "my title" || thread["archived"] != true {
		t.Fatal(thread, e)
	}
	read := func() []M {
		t.Helper()
		v, e := rows(s.db, messages+ordered, thread["id"])
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	prior := read()
	if len(prior) != 3 || !strings.Contains(encode(prior[0]), "local edit") || prior[2]["parentId"] != prior[1]["id"] {
		t.Fatal(prior)
	}
	write("sessions/rollout-first.jsonl", strings.ReplaceAll(firstHistory, "private body", "changed")+moreHistory)
	if n := sync(); num(n, "messages") != 2 || num(n, "created") != 0 {
		t.Fatal(n)
	}
	after := read()
	if len(after) != 5 || after[2]["parentId"] != prior[0]["id"] || after[4]["parentId"] != after[2]["id"] ||
		!strings.Contains(encode(after[1]), "private body") {
		t.Fatal(after)
	}
	if _, e = s.db.Exec("DELETE FROM chat_threads WHERE id=?", thread["id"]); e != nil {
		t.Fatal(e)
	}
	write("sessions/rollout-first.jsonl", firstHistory)
	if n := sync(); num(n, "deleted") != 1 || len(read()) != 0 {
		t.Fatal(n)
	}
	delete(m, "instructions")
	delete(m, "connectors")
	m["restore"] = true
	m["revision"] = api("POST", "/preview", req)["revision"]
	if n := api("POST", "/apply", m); num(n, "created") != 1 || num(n, "messages") != 2 {
		t.Fatal(n)
	}
	for _, enabled := range []bool{false, true} {
		api("PUT", "", M{"confirmed": true, "enabled": enabled, "id": id})
		if _, e = s.db.Exec("UPDATE bq_import_sources SET last=0"); e != nil {
			t.Fatal(e)
		}
		s.syncAvailableHistories(false)
		plan := obj(list(api("GET", "", nil)["plans"])[0])
		if plan["is_enabled"] != enabled || (num(plan, "last") != 0) != enabled {
			t.Fatal(plan)
		}
	}
	if e = os.Rename(dir, dir+".old"); e != nil {
		t.Fatal(e)
	}
	write("sessions/rollout-first.jsonl", firstHistory)
	agentAPI(t, s, "POST", importRoute+"/sync", M{"confirmed": true, "id": id}, 400)
	if !strings.Contains(encode(api("GET", "", nil)), "目录已更换") {
		t.Fatal("directory replacement missed")
	}
	api("DELETE", "", M{"confirmed": true, "id": id})
	if n, _ := one(s.db, "SELECT count(*) AS n FROM chat_threads"); num(n, "n") != 2 ||
		len(list(api("GET", "", nil)["plans"])) != 0 {
		t.Fatal(n)
	}
}

func TestHistoryImportGuards(t *testing.T) {
	s, dir, write := historyFixture(t)
	call := func(path string, m M, status int) M {
		t.Helper()
		return agentAPI(t, s, "POST", importRoute+path, m, status)
	}
	req := M{"source": "codex", "directory": dir, "all": true, "create_projects": true}
	call("/preview", req, 400)
	req["confirmed"] = true
	r := WithClientLocation(httptest.NewRequest("POST", "/api/"+importRoute+"/preview", nil), false, true)
	if _, e := s.historyImportsHTTP(r, "/preview", req); !errors.Is(e, noAccess) {
		t.Fatal(e)
	}
	call("/preview", M{"source": "bqtrain", "directory": s.root, "confirmed": true}, 400)
	req["revision"] = call("/preview", req, 200)["revision"]
	write("sessions/rollout-first.jsonl", firstHistory+moreHistory)
	call("/apply", req, 400)
	req["revision"] = call("/preview", req, 200)["revision"]
	req["instructions"] = true
	call("/apply", req, 400)
	for _, table := range []string{"chat_threads", "chat_projects", "chat_messages", "bq_import_map", "bq_import_messages"} {
		n, err := one(s.db, "SELECT count(*) AS n FROM "+table)
		if err != nil || num(n, "n") != 0 {
			t.Fatal(table, err, n)
		}
	}
	if files, e := os.ReadDir(join(s.root, projectHome)); e != nil || len(files) > 0 {
		t.Fatal(e, files)
	}
	req["instructions"] = false
	call("/apply", req, 200)
	if _, e := s.db.Exec("DELETE FROM chat_messages WHERE role='assistant'"); e != nil {
		t.Fatal(e)
	}
	req["revision"] = call("/preview", req, 200)["revision"]
	req["restore"] = true
	if out := call("/apply", req, 200); num(out, "messages") != 2 {
		t.Fatal(out)
	}
	ctx, done, e := s.startHistoryTask(context.Background(), "/apply")
	if e != nil {
		t.Fatal(e)
	}
	defer done()
	call("/preview", req, 400)
	call("/cancel", req, 200)
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("import not canceled")
	}
}

func TestHistoryFilesRoundTrip(t *testing.T) {
	s := testService(t)
	for n, id := range []string{"recent", "archived", "older"} {
		if e := putThread(s.db, M{"id": id, "title": id, "createdAt": 1, "updatedAt": now() - int64(n)*86400000*5, "modelType": "base", "settings": M{"computerSession": "test-private"}, "archived": n == 1}); e != nil {
			t.Fatal(e)
		}
		if e := putMessage(s.db, M{"id": id + "-a", "role": "user", "threadId": id, "createdAt": 1, "content": []M{{"type": "text", "text": "message " + id}}}); e != nil {
			t.Fatal(e)
		}
	}
	endpoint := "/api/chat/export?scope=selected&archived=all&range=week&format="
	selected := M{"ids": []string{"recent", "archived", "older"}}
	for _, format := range []string{"json", "jsonl", "markdown", "zip", "markdown-zip"} {
		rec := mediaCall(t, s, "POST", endpoint+format, selected, 200)
		if !strings.HasSuffix(format, "zip") &&
			(strings.Contains(rec.Body.String(), "older") || !strings.Contains(rec.Body.String(), "message archived") || strings.Contains(rec.Body.String(), "test-private")) {
			t.Fatal(format, rec.Body.String())
		}
		var buf bytes.Buffer
		writer := multipart.NewWriter(&buf)
		name := map[string]string{"json": "archive.json", "jsonl": "archive.jsonl", "markdown": "history.md", "zip": "archive.zip", "markdown-zip": "batch.zip"}[format]
		part, e := writer.CreateFormFile("file", name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = part.Write(rec.Body.Bytes()); e != nil {
			t.Fatal(e)
		}
		if e = writer.Close(); e != nil {
			t.Fatal(e)
		}
		result := mediaResponse(
			t,
			s,
			"POST",
			"/api/chat/import-files",
			buf.Bytes(),
			"Content-Type",
			writer.FormDataContentType(),
		)
		if len(list(result["files"])) == 0 || num(result, "skipped") != 0 ||
			!strings.Contains(encode(result), "message recent") ||
			!strings.Contains(encode(result), "message archived") ||
			strings.Contains(encode(result), "test-private") {
			t.Fatal(format, result)
		}
	}
	mediaCall(t, s, "POST", endpoint+"json", M{"ids": []string{}}, 400)
	mediaCall(t, s, "GET", "/api/chat/export?range=invalid", nil, 400)
	out := mediaResponse(
		t,
		s,
		"POST",
		"/api/chat/export?scope=selected&projects=false&format=json",
		M{"ids": []string{"older"}},
	)
	if len(list(out["threads"])) != 1 || len(list(out["projects"])) != 0 ||
		obj(list(out["threads"])[0])["id"] != "older" {
		t.Fatal(out)
	}
}

func TestHistoryFilesBatchAtomic(t *testing.T) {
	s := testService(t)
	for _, id := range []string{"a", "b"} {
		if e := putThread(s.db, M{"id": id, "title": "chat", "modelType": "base", "createdAt": now()}); e != nil {
			t.Fatal(e)
		}
	}
	post := func(id string, messages []M, code int) M {
		t.Helper()
		return agentAPI(t, s, "PUT", "chat/threads/"+id+"/messages?echoMessages=false", M{"messages": messages}, code)
	}
	msg := func(thread, id string, parent any) M {
		return M{
			"threadId":  thread,
			"id":        id,
			"parentId":  parent,
			"role":      "user",
			"content":   []M{{"type": "text", "text": id}},
			"createdAt": now(),
		}
	}
	out := post("a", []M{msg("a", "two", "one"), msg("a", "one", nil)}, 200)
	if num(out, "saved") != 2 || out["messages"] != nil {
		t.Fatal(out)
	}
	post("b", []M{msg("b", "three", "one")}, 400)
	post("a", []M{msg("a", "three", "two"), msg("a", "one", nil)}, 400)
	post("a", []M{msg("a", "three", "four"), msg("a", "four", "three")}, 400)
	if v, e := rows(s.db, messages, "a"); e != nil || len(v) != 2 {
		t.Fatal(v, e)
	}
	post("a", []M{msg("a", "three", "two")}, 200)
}
