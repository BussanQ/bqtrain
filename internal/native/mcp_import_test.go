package native

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const connectorsRoute = "mcp/servers/"

func TestMCPImportLifecycle(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cfg := M{"mcpServers": M{
		"remote": M{"url": "https://example.org/mcp", "headers": M{"Authorization": "Bearer synthetic-secret"}},
		"fixture": M{
			"command":       exe,
			"args":          []string{"-test.run=^TestAgentStdioHelper$"},
			"env":           M{"BQ_SYNTHETIC_MCP": "1"},
			"enabled_tools": []string{"read"},
		},
		"unsafe": M{"url": "http://example.com/"},
	}}
	p := func(path string, m M, status int) M { return agentAPI(t, s, "POST", connectorsRoute+path, m, status) }
	report := p("parse", M{"text": encode(cfg)}, 200)
	if strings.Contains(encode(report), "synthetic-secret") || len(list(report["servers"])) != 2 ||
		len(list(report["errors"])) != 1 {
		t.Fatal(report)
	}
	for _, example := range []string{`[mcp_servers.fixture]
url="https://example.org/mcp"`, `mcp_servers:
  fixture:
    url: https://example.org/mcp`, "https://example.org/mcp", `"` + exe + `" "two words"`} {
		if r := p("parse", M{"text": example}, 200); len(list(r["servers"])) != 1 {
			t.Fatal(r)
		}
	}
	p("import", M{"config": cfg}, 400)
	out := p("import", M{"config": cfg, "confirmed": true}, 200)
	if len(list(out["created"])) != 2 || strings.Contains(encode(out), "synthetic-secret") {
		t.Fatal(out)
	}
	remote := list(out["created"])[1].(string)
	id := list(out["created"])[0].(string)
	pub := agentAPI(t, s, "GET", connectorsRoute+remote, nil, 200)
	if pub["display_name"] != "remote" || pub["is_enabled"] != false || pub["has_key"] != true ||
		strings.Contains(encode(pub), "synthetic-secret") {
		t.Fatal(pub)
	}
	headers, err := s.headers(s.db, remote)
	if err != nil || headers["Authorization"] != "Bearer synthetic-secret" {
		t.Fatal("lost imported header")
	}
	stored, e := connector(s.db, id)
	if e != nil || stored["is_enabled"] != false || len(list(stored["tools"])) != 0 ||
		!connectorDisabled(stored, "unlisted") {
		t.Fatal(stored, e)
	}
	again := p("import", M{"config": cfg, "confirmed": true}, 200)
	if len(list(again["skipped"])) != 2 {
		t.Fatal(again)
	}
	replace := M{"mcpServers": M{"remote": M{"url": "https://example.com/next"}}}
	updated := p("import", M{"config": replace, "confirmed": true, "replace": true}, 200)
	if len(list(updated["updated"])) != 1 {
		t.Fatal(updated)
	}
	if val, e := s.headers(s.db, remote); e != nil || len(val) != 0 {
		t.Fatal("old headers retained")
	}
	if got := agentAPI(t, s, "GET", connectorsRoute+remote, nil, 200); got["url"] != "https://example.com/next" ||
		got["updated_at"] == pub["updated_at"] {
		t.Fatal(got)
	}
}
func TestMCPImportLocal(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(key, home)
	}
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	s := testService(t)
	s.cfg.Tools = true
	file := join(home, ".codex", "config.toml")
	if e := os.Mkdir(join(home, ".codex"), 0700); e != nil {
		t.Fatal(e)
	}
	body := []byte(`[mcp_servers.demo]
url="https://example.org/path"
[mcp_servers.demo.http_headers]
Authorization="Bearer private-fixture-header"
`)
	if e := os.WriteFile(file, body, 0600); e != nil {
		t.Fatal(e)
	}
	scan := func() M {
		out := agentAPI(t, s, "POST", connectorsRoute+"import/local/scan", M{"confirmed": true}, 200)
		if strings.Contains(encode(out), "private-fixture-header") || len(list(out["servers"])) != 1 {
			t.Fatal(out)
		}
		return obj(list(out["servers"])[0])
	}
	item := scan()
	chosen := M{"confirmed": true, "source": item["source"], "revision": item["revision"], "names": []string{"demo"}}
	if e := os.WriteFile(file, append(body, '\n'), 0600); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "POST", connectorsRoute+"import/local", chosen, 400)
	chosen["revision"] = scan()["revision"]
	response := agentAPI(t, s, "POST", connectorsRoute+"import/local", chosen, 200)
	if len(list(response["created"])) != 1 {
		t.Fatal(response)
	}
	r := httptest.NewRequest("POST", "/api/"+connectorsRoute+"import/local/scan", bytes.NewReader(nil))
	if _, e := s.importConnector(WithClientLocation(r, false, true), "import/local/scan", M{"confirmed": true}); e != noAccess {
		t.Fatal("remote scan")
	}
}
func TestConnectorCatalog(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	response := mediaCall(t, s, "GET", "/api/"+connectorsRoute+"connectors", nil, 200)
	var catalog []M
	if json.Unmarshal(response.Body.Bytes(), &catalog) != nil || len(catalog) != 26 {
		t.Fatal(len(catalog))
	}
	for _, info := range catalog {
		row := M{
			"display_name": info["name"],
			"connector_id": info["id"],
			"url":          info["url"],
			"use_oauth":    info["auth"] == "oauth",
		}
		agentAPI(t, s, "POST", connectorsRoute, row, 200)
		row["url"] = "https://untrusted.invalid"
		agentAPI(t, s, "POST", connectorsRoute, row, 400)
	}
}

func TestMCPImportTokenChange(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, home)
	}
	s := testService(t)
	s.cfg.Tools = true
	dir := join(home, ".config", "opencode")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	doc := `// test
{"mcp":{"tool":{"type":"remote","url":"https://example.invalid/mcp",/* comment */
"headers":{"Authorization":"Bearer rotated-fixture","X-Extra":"do not use",},},},}`
	if e := os.WriteFile(join(dir, "opencode.jsonc"), []byte(doc), 0600); e != nil {
		t.Fatal(e)
	}
	for _, text := range []string{doc, "# codex\n[mcp_servers.tool]\nurl=\"https://example.invalid/mcp\"", "# yaml\nmcp_servers:\n  tool:\n    url: https://example.invalid/mcp"} {
		report := agentAPI(t, s, "POST", connectorsRoute+"parse", M{"text": text}, 200)
		if len(list(report["servers"])) != 1 || strings.Contains(encode(report), "rotated-fixture") {
			t.Fatal(report)
		}
	}
	cfg := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{
			"display_name": "old",
			"url":          "https://example.invalid/mcp",
			"is_enabled":   true,
			"headers":      M{"Authorization": "Bearer previous-fixture", "X-Extra": "keep"},
		},
		200,
	)
	wrong := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{"display_name": "different", "url": "https://example.invalid/other"},
		200,
	)
	preview := agentAPI(t, s, "POST", connectorsRoute+"import/local/scan", M{"confirmed": true}, 200)
	if strings.Contains(encode(preview), "rotated-fixture") || len(list(preview["servers"])) != 1 {
		t.Fatal(preview)
	}
	row := obj(list(preview["servers"])[0])
	if len(list(row["matches"])) != 1 {
		t.Fatal(row)
	}
	req := M{
		"confirmed":     true,
		"source":        row["source"],
		"revision":      row["revision"],
		"names":         []string{"tool"},
		"server_id":     wrong["id"],
		"if_updated_at": wrong["updated_at"],
	}
	route := connectorsRoute + "import/local/token"
	agentAPI(t, s, "POST", route, req, 400)
	req["server_id"], req["if_updated_at"] = cfg["id"], cfg["updated_at"]
	agentAPI(t, s, "POST", route, req, 200)
	agentAPI(t, s, "POST", route, req, 400)
	h, e := s.headers(s.db, str(cfg, "id"))
	if e != nil || h["X-Extra"] != "keep" || h["Authorization"] != "Bearer rotated-fixture" {
		t.Fatal("wrong rotated fields")
	}
	changed, e := connector(s.db, str(cfg, "id"))
	if e != nil || changed["is_enabled"] != false || changed["updated_at"] == cfg["updated_at"] {
		t.Fatal("stale grants")
	}
}
