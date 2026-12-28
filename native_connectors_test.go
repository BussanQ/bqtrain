package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestConnectorBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright")
	}
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR"} {
		t.Setenv(key, home)
	}
	if e := os.WriteFile(filepath.Join(home, "config.toml"), []byte("[mcp_servers.localfixture]\nurl=\"https://example.invalid/fixture\"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	var origin string
	var calls, approved atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		emit := func(v data) { _ = json.NewEncoder(w).Encode(v) }
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			emit(data{"resource": origin + "/mcp", "authorization_servers": []string{origin}})
		case "/.well-known/oauth-authorization-server":
			emit(
				data{
					"issuer":                           origin,
					"authorization_endpoint":           origin + "/signin",
					"registration_endpoint":            origin + "/register",
					"token_endpoint":                   origin + "/token",
					"code_challenge_methods_supported": []string{"S256"},
				},
			)
		case "/register":
			emit(data{"client_id": "fixture"})
		case "/token":
			if r.FormValue("code") != "fixture-code" {
				t.Error("unexpected code")
			}
			emit(data{"access_token": "fixture-token", "token_type": "Bearer", "expires_in": 7200})
		case "/mcp":
			calls.Add(1)
			if r.Header.Get("Authorization") != "Bearer fixture-token" {
				t.Error("invalid login")
			}
			var req data
			_ = json.NewDecoder(r.Body).Decode(&req)
			result := data{}
			switch req["method"] {
			case "initialize":
				result = data{"protocolVersion": "2025-03-26"}
			case "resources/read":
				result["contents"] = []data{
					{"uri": "ui://fixture/read", "mimeType": "text/html;profile=mcp-app", "text": appTestDocument},
				}
			case "tools/call":
				approved.Add(1)
				if !strings.Contains(encodeTest(req["params"]), "after-rejection") {
					t.Error("unapproved app tool called")
				}
				result["content"] = []data{{"type": "text", "text": "done"}}
			case "tools/list":
				result["tools"] = []data{
					{
						"name":        "fixture_read",
						"description": "fixture tool",
						"inputSchema": data{
							"type":       "object",
							"properties": data{"query": data{"type": "string"}},
							"required":   []string{"query"},
						},
						"annotations": data{"readOnlyHint": true},
						"_meta":       data{"ui": data{"resourceUri": "ui://fixture/read"}},
					},
				}
			}
			emit(data{"id": req["id"], "jsonrpc": "2.0", "result": result})
		default:
			http.NotFound(w, r)
		}
	}))
	defer endpoint.Close()
	origin = endpoint.URL
	t.Setenv("BQ_TEST_ENDPOINT", origin)
	a := localApp(t, t.TempDir(), hostenv.Config{Tools: true})
	browserFixture(t, a, "connectors")
	if calls.Load() == 0 || approved.Load() != 1 || a.State().PID != 0 {
		t.Fatal("tool refresh or worker state")
	}
}

func encodeTest(v any) string { b, _ := json.Marshal(v); return string(b) }

const appTestDocument = `<body><b>Offline fixture</b>
<script>
function request(id,method,params={}){parent.postMessage({jsonrpc:'2.0',id,method,params},'*')}
addEventListener('message',({data})=>{
 if(data.id===1&&data.result?.protocolVersion==='2026-01-26')request(2,'tools/call',{name:'fixture_read',arguments:{query:'deny-this'}})
 if(data.id===2&&data.error)request(3,'tools/call',{name:'fixture_read',arguments:{query:'after-rejection'}})
 if(data.id===3&&data.result?.content?.[0]?.text==='done')request(4,'ui/open-link',{url:'https://example.invalid/fixture'})
})
request(1,'ui/initialize',{protocolVersion:'2026-01-26'})
</script></body>`
