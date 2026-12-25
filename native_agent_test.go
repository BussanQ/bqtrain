package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"bqtrain/internal/studio"
)

func TestDesktopAgentBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright")
	}
	var searches atomic.Int32
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body data
		if r.Method == "POST" {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			if body["tools"] == nil || body["native_tools"] != nil || body["session_id"] != nil {
				t.Error("unexpected provider payload")
			}
			messages := body["messages"].([]any)
			last := messages[len(messages)-1].(data)
			if last["content"] == "fixture search" {
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"fixture-id","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"sample\"}"}},{"id":"lookup","type":"function","function":{"name":"search_knowledge_base","arguments":"{\"query\":\"星云灯塔\"}"}}]},"finish_reason":"tool_calls"}]}`)
			} else if last["role"] == "tool" {
				if last["tool_call_id"] == "lookup" && (!strings.Contains(last["content"].(string), "星云灯塔坐标在南岸") || messages[len(messages)-2].(data)["tool_call_id"] != "fixture-id") {
					t.Error("retrieval pairing or budget")
				}
				text := "search-complete"
				if strings.Contains(last["content"].(string), "拒绝") {
					text = "request-denied"
				}
				fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, text)
			} else {
				fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"fixture-id","type":"function","function":{"name":"web_search","arguments":"{\"query\":\"sample\"}"}}]},"finish_reason":"tool_calls"}]}`)
			}
		case "/search":
			if r.URL.Query().Get("q") != "sample" {
				t.Error("query missing")
			}
			searches.Add(1)
			fmt.Fprint(w, `{"results":[{"title":"Fixture source","url":"https://example.invalid/fixture","content":"answer"}]}`)
		case "/mcp":
			result := data{"protocolVersion": "2025-03-26"}
			if body["method"] == "tools/list" {
				result = data{"tools": []data{{"name": "fixture_read", "description": "synthetic tool", "inputSchema": data{"type": "object"}}}}
			}
			json.NewEncoder(w).Encode(data{"id": body["id"], "jsonrpc": "2.0", "result": result})
		default:
			http.NotFound(w, r)
		}
	}))
	defer endpoint.Close()
	t.Setenv("BQ_TEST_ENDPOINT", endpoint.URL)
	a := localApp(t, t.TempDir(), studio.Config{Tools: true})
	call(t, a, "/api/providers/", "POST", data{"display_name": "fixture", "provider_type": "custom", "base_url": endpoint.URL + "/v1", "manual_models": []string{"agent-test"}})
	call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"toolsEnabled": true, "webFetchToolsEnabled": true, "permissionMode": "ask", "maxTokens": 80}})
	browserFixture(t, a, "agent")
	if a.State().PID != 0 || searches.Load() != 2 {
		t.Fatalf("studio started or unapproved search: %d", searches.Load())
	}
}

func TestDesktopAgentRemote(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/login" {
			io.WriteString(w, `{"access_token":"fixture","refresh_token":"fixture"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing identity")
		}
		io.WriteString(w, `{"remote":true}`)
	}))
	defer remote.Close()
	root := t.TempDir()
	a := remoteApp(t, root, remote.URL, "user", "mock")
	for _, path := range []string{"rag/knowledge-bases", "mcp/servers/", "settings/web-search", "inference/tool-confirm", "scheduled-tasks", "scheduled-tasks/native-resources"} {
		if !strings.Contains(call(t, a, "/api/"+path, "GET", nil), "remote") {
			t.Fatal(path)
		}
	}
	if _, e := os.Stat(filepath.Join(root, "studio")); !os.IsNotExist(e) {
		t.Fatal("unexpected local database")
	}
}
