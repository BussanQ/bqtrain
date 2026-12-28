package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestToolCatalogPaging(t *testing.T) {
	all := map[string]toolSpec{"ask_user": questionSpec()}
	for i := 0; i < 72; i++ {
		name := fmt.Sprintf("mcp_fixture_%02d", i)
		all[name] = toolSpec{
			name:    name,
			source:  "bqm-fixture",
			display: "test / " + name,
			remote:  name,
			schema:  toolParameters(M{"query": toolString(100)}, "query"),
			allow:   i%2 == 0,
		}
	}
	catalog, e := newToolCatalog(all, "auto", 8192, false)
	if e != nil || len(catalog.pending()) != 72 || len(catalog.definitions()) != 2 {
		t.Fatal(e)
	}
	if _, e = newToolCatalog(all, "all", 8192, false); e == nil {
		t.Fatal("too many")
	}
	if _, e = newToolCatalog(all, "auto", 8192, true); e == nil {
		t.Fatal("background changed")
	}
	call := M{"id": "id", "function": M{"name": "mcp_fixture_01", "arguments": `{"query":"example"}`}}
	if _, e := planCalls([]any{call}, catalog.active, map[string]bool{}, false); e != noAccess {
		t.Fatal("hidden call")
	}
	next := 0
	seen := map[string]bool{}
	for n := 0; n < 72; n++ {
		report, e := catalog.search(M{"query": "fixture", "offset": next}, 400)
		if e != nil || len(report) > 400 {
			t.Fatal(e, report)
		}
		var p M
		if json.Unmarshal([]byte(report), &p) != nil || num(p, "matches") != 72 {
			t.Fatal(report)
		}
		current := list(p["tools"])
		if len(current) == 0 || len(current) > 6 || len(catalog.definitions()) != len(current)+2 {
			t.Fatal(report)
		}
		for _, row := range current {
			key := str(obj(row), "name")
			if seen[key] || all[key].source != catalog.active[key].source || catalog.active[key].allow != all[key].allow {
				t.Fatal(report)
			}
			seen[key] = true
		}
		if next = num(p, "next_offset"); next == 0 {
			break
		}
	}
	if len(seen) != 72 {
		t.Fatal(len(seen))
	}
	if report, e := catalog.search(M{"query": "mcp_fixture_01"}, 1024); e != nil ||
		catalog.active["mcp_fixture_01"].name == "" {
		t.Fatal(report, e)
	}
	if proposals, e := planCalls([]any{call}, catalog.active, map[string]bool{}, false); e != nil ||
		proposals[0].spec.allow {
		t.Fatal("lost permission gate", e)
	}
	if _, e = catalog.search(M{"query": "unavailable"}, 1024); e != nil || len(catalog.active) != 2 {
		t.Fatal(e)
	}
}

func TestToolCatalogDiscovery(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var ran, turns atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload M
		json.NewDecoder(r.Body).Decode(&payload)
		if payload["method"] == "tools/call" {
			ran.Add(1)
		}
		if payload["id"] == nil {
			w.WriteHeader(202)
			return
		}
		reply := mcpResult(payload)
		if payload["method"] == "tools/list" {
			result := obj(reply["result"])
			result["tools"] = append(result["tools"].([]M), M{"name": "never", "inputSchema": M{"type": "object"}})
		}
		json.NewEncoder(w).Encode(reply)
	}))
	defer mock.Close()
	const root = "mcp/servers/"
	cfg := agentAPI(t, s, "POST", root, M{"is_enabled": true, "url": mock.URL, "display_name": "synthetic"}, 200)
	id := str(cfg, "id")
	agentAPI(t, s, "POST", root+id+"/refresh", M{}, 200)
	agentAPI(t, s, "PUT", root+id, M{"disabled_tools": []string{"never"}}, 200)
	m := M{
		"thread_id":      "",
		"session_id":     "test",
		"mcp_enabled":    true,
		"enable_tools":   true,
		"mcp_server_ids": []any{id},
		"mcp_load_mode":  "defer",
		"stream":         true,
		"messages":       []any{M{"role": "user", "content": "read"}},
	}
	preview := agentAPI(t, s, "POST", "chat/context", M{"request": m}, 200)
	if len(list(preview["tools"])) != 1 || len(list(preview["deferred"])) != 1 ||
		strings.Contains(encode(preview), "never") ||
		num(obj(preview["groups"]), "mcp") == 0 {
		t.Fatal(preview)
	}
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request M
		json.NewDecoder(r.Body).Decode(&request)
		defs := list(request["tools"])
		if strings.Contains(encode(defs), "never") {
			t.Error("disabled tool exposed")
		}
		n := turns.Add(1)
		if n >= 3 {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"done"}}]}`)
			return
		}
		f := M{}
		switch n {
		case 1:
			if len(defs) != 1 || obj(obj(defs[0])["function"])["name"] != catalogSearch {
				t.Error(defs)
			}
			f = M{"name": catalogSearch, "arguments": `{"query":"read"}`}
		case 2:
			if ran.Load() != 0 || len(defs) != 2 {
				t.Error("discovery contacted connector or missing schema")
				return
			}
			f = M{"name": obj(obj(defs[1])["function"])["name"], "arguments": `{"query":"steam"}`}
		}
		json.NewEncoder(w).
			Encode(M{"choices": []M{{"finish_reason": "tool_calls", "message": M{"tool_calls": []M{{"id": fmt.Sprint(n), "function": f}}}}}})
	}))
	defer stub.Close()
	approvals := 0
	out, _, e := s.agentLoop(t.Context(), &server{base: stub.URL, tools: true}, m, nil, func(chunk M) error {
		if chunk["type"] != "tool_start" {
			return nil
		}
		if chunk["approval_id"] == nil {
			t.Error("approval omitted")
		}
		approvals++
		_, e := s.confirmTool(
			"inference/tool-confirm",
			M{"approval_id": chunk["approval_id"], "decision": "allow", "session_id": "test"},
		)
		return e
	})
	if e != nil || out["content"] != "done" || approvals != 2 || ran.Load() != 1 {
		t.Fatal(e, out, approvals, ran.Load())
	}
}
