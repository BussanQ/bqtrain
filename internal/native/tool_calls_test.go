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

func TestToolArgumentRepair(t *testing.T) {
	spec := questionSpec()
	allowed := map[string]toolSpec{"ask_user": spec}
	canonical := `{"question":"okay"}`
	call := func(id, name, raw string) M { return M{"id": id, "function": M{"name": name, "arguments": raw}} }
	for _, text := range []string{encode(canonical), "```json\n" + canonical + "\n```", `{/*note*/"question":"okay",}`} {
		message := call("id", "ask_user", text)
		data := []any{message}
		used := map[string]bool{}
		if _, e := planCalls(data, allowed, used, false); e != errToolArguments || used["id"] {
			t.Fatal(text, e)
		}
		proposed, e := planCalls(data, allowed, used, true)
		if e != nil || !proposed[0].repaired || proposed[0].args["question"] != "okay" ||
			obj(message["function"])["arguments"] != canonical {
			t.Fatal(text, e)
		}
		if _, e = planCalls(data, allowed, used, true); e != noAccess {
			t.Fatal("duplicate id")
		}
	}
	for _, bad := range []string{`{"question":false}`, `{"question":"ok","tool":"other"}`, `{"question":"a","question":"b"}`, `{"question":"x","\u0071uestion":"y"}`, "{}", "[]", "null", "no JSON", canonical + " trailing", canonical + canonical} {
		used := map[string]bool{}
		if _, e := planCalls([]any{call("a", "ask_user", canonical), call("b", "ask_user", bad)}, allowed, used, true); e != errToolArguments ||
			len(used) > 0 {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, e := planCalls([]any{call("a", "unknown", canonical)}, allowed, map[string]bool{}, true); e != noAccess {
		t.Fatal("unapproved tool")
	}
	if _, e := planCalls([]any{call("x", "ask_user", canonical), call("x", "ask_user", canonical)}, allowed, map[string]bool{}, true); e != noAccess {
		t.Fatal("duplicate")
	}
}

func TestAgentAutomaticRetryAndDedup(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	id := queueThread(t, s)
	makeChatFolder(t, s, id)
	const valid = `{"path":"keep"}`
	for _, tc := range []struct {
		name                                 string
		dedup, nudge, heal                   bool
		first                                string
		expectedCalls, approvals, duplicates int
		fails                                bool
	}{
		{"retry", true, true, true, "{}", 4, 1, 1, false},
		{"once", true, true, true, "{}", 2, 0, 0, true},
		{"strict", false, false, false, "{}", 1, 0, 0, true},
		{"twice", false, false, false, valid, 4, 3, 0, false},
		{"heal", true, false, true, `{"path":"keep",}`, 4, 1, 2, false},
		{"zero", false, false, false, valid, 0, 0, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload M
				if json.NewDecoder(r.Body).Decode(&payload) != nil {
					t.Error("decode")
				}
				n := int(calls.Add(1))
				messages := list(payload["messages"])
				if n == 2 && tc.nudge &&
					!strings.Contains(str(obj(messages[len(messages)-1]), "content"), "Nothing ran") {
					t.Error("retry missing")
				}
				if n == 4 {
					fmt.Fprint(w, `{"choices":[{"message":{"content":"done"}}]}`)
					return
				}
				raw := valid
				if n == 1 || tc.name == "once" {
					raw = tc.first
				}
				choice := M{
					"finish_reason": "tool_calls",
					"message": M{
						"tool_calls": []M{{"id": fmt.Sprint(n), "function": M{"name": "read_file", "arguments": raw}}},
					},
				}
				json.NewEncoder(w).Encode(M{"choices": []M{choice}})
			}))
			defer mock.Close()
			payload := M{
				"thread_id":              id,
				"session_id":             id,
				"stream":                 true,
				"sandbox_level":          "high",
				"enabled_tools":          []any{"read_file"},
				"messages":               []any{M{"role": "user", "content": "read"}},
				"auto_heal_tool_calls":   tc.heal,
				"nudge_tool_calls":       tc.nudge,
				"deduplicate_tool_calls": tc.dedup,
			}
			if tc.name == "zero" {
				payload["max_tool_calls_per_message"] = 0
			}
			approvals, duplicates := 0, 0
			_, _, err := s.agentLoop(
				t.Context(),
				&server{base: mock.URL, tools: true},
				payload,
				nil,
				func(chunk M) error {
					if chunk["type"] != "tool_start" {
						return nil
					}
					if obj(chunk["provenance"])["duplicate"] == true {
						duplicates++
						if chunk["approval_id"] != nil {
							t.Error("extra approval")
						}
						return nil
					}
					approvals++
					if obj(chunk["arguments"])["path"] != "keep" ||
						tc.name == "heal" && obj(chunk["provenance"])["repaired"] != true {
						t.Error("unreviewed correction")
					}
					_, e := s.confirmTool(
						"inference/tool-confirm",
						M{"session_id": id, "approval_id": chunk["approval_id"], "decision": "allow"},
					)
					return e
				},
			)
			if (err != nil) != tc.fails || int(calls.Load()) != tc.expectedCalls || approvals != tc.approvals ||
				duplicates != tc.duplicates {
				t.Fatal(err, calls.Load(), approvals, duplicates)
			}
		})
	}
}
