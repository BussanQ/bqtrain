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

func TestWorkerFunctionFrames(t *testing.T) {
	tools := toolRequest{
		"view": M{"type": "object", "properties": M{"x": M{"type": "integer"}, "label": M{"type": "string"}}},
	}
	for _, s := range []string{`{"name":"view","arguments":{}}`, `Try <tool_call>{"name":"view","arguments":{}}</tool_call>`, "<think><tool_call></tool_call></think>"} {
		if calls, e := workerCalls(s, tools); e != nil || len(calls) > 0 {
			t.Fatal(s, e, calls)
		}
	}
	for _, s := range []string{`<tool_call>{"name":"unknown","arguments":{}}</tool_call>`, `<tool_call>{"name":"view","arguments":{}}`, "<tool_call><function=view><parameter=x>1</parameter><parameter=x>2</parameter></function></tool_call>"} {
		if _, e := workerCalls(s, tools); e == nil {
			t.Fatal("accepted", s)
		}
	}
	for _, s := range []string{
		`<tool_call>{"name":"view","arguments":{"x":2,"label":"go"}}</tool_call>`,
		`<|python_tag|>{"name":"view","parameters":{"x":2,"label":"go"}}`,
		`<tool_call><function=view><parameter=x>2</parameter><parameter=label>go</parameter></function></tool_call>`,
	} {
		calls, e := workerCalls(s, tools)
		if e != nil || len(calls) != 1 || obj(obj(calls[0])["function"])["arguments"] != `{"label":"go","x":2}` {
			t.Fatal(s, e, calls)
		}
	}
	schema := M{
		"type": "json_schema",
		"json_schema": M{
			"schema": M{"type": "object", "required": []any{"v"}, "properties": M{"v": M{"type": "integer"}}},
		},
	}
	if _, e := workerStructured(`{"v":42}`, schema); e != nil {
		t.Fatal(e)
	}
	if _, e := workerStructured(`{"v":"42"}`, schema); e == nil {
		t.Fatal("invalid schema")
	}
	if _, e := workerStructured(`{"v":"42"}`, M{"type": "json_schema", "json_schema": M{"schema": M{"$ref": "https://invalid.invalid/schema"}}}); e == nil {
		t.Fatal("external schema")
	}
}
func TestWorkerToolApproval(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	thread := queueThread(t, s)
	var requests atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		if e := json.NewDecoder(r.Body).Decode(&m); e != nil {
			t.Error(e)
			return
		}
		if m["stream"] == true || len(list(m["tools"])) != 1 {
			t.Error("missing tool definition")
		}
		var text string
		if requests.Add(1) == 1 {
			text = `<tool_call>{"name":"ask_user","arguments":{"question":"Continue?"}}</tool_call>`
		} else {
			if !strings.Contains(encode(m["messages"]), "confirmed by user") {
				t.Error("missing approval")
			}
			text = "done"
		}
		fmt.Fprint(
			w,
			encode(
				M{
					"model":   m["model"],
					"choices": []M{{"message": M{"role": "assistant", "content": text}, "finish_reason": "stop"}},
				},
			),
		)
	}))
	defer mock.Close()
	srv := &server{alias: "fixture", engine: "mlx-vlm", base: mock.URL, tools: true}
	req := M{
		"thread_id":     thread,
		"session_id":    thread,
		"stream":        true,
		"enabled_tools": []any{"ask_user"},
		"messages":      []any{M{"role": "user", "content": "go"}},
	}
	approvals := 0
	msg, _, e := s.agentLoop(t.Context(), srv, req, nil, func(chunk M) error {
		if chunk["type"] == "tool_start" {
			approvals++
			_, err := s.confirmTool(
				"inference/tool-confirm",
				M{
					"approval_id": chunk["approval_id"],
					"session_id":  thread,
					"decision":    "allow",
					"answer":      "confirmed by user",
				},
			)
			return err
		}
		if strings.Contains(encode(chunk), "<tool_call>") {
			t.Error("tool frame shown as answer")
		}
		return nil
	})
	if e != nil || msg["content"] != "done" || requests.Load() != 2 || approvals != 1 {
		t.Fatal(e, msg, requests.Load(), approvals)
	}
}
