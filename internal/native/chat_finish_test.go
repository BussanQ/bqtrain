package native

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestChatFinishReason(t *testing.T) {
	text := M{"type": "text", "text": "hello"}
	thought := M{"type": "reasoning", "text": "working"}
	tool := M{"type": "tool-call"}
	stats := chatStats{input: 32, tokens: 16}
	for _, v := range []struct {
		finish string
		parts  []M
		cut    bool
		ctx    int
		want   string
	}{
		{"stop", nil, false, 0, "empty"},
		{"stop", []M{thought, {"type": "text", "text": " \n"}}, true, 0, "empty"},
		{"stop", []M{text}, true, 0, "quote_cut"},
		{"stop", []M{thought, text}, false, 0, ""},
		{"stop", []M{tool}, true, 0, ""},
		{"length", []M{text}, true, 0, "length"},
		{"max_tokens", []M{text}, false, 49, "length"},
		{"length", []M{tool, text}, false, 48, "length"},
		{"length", []M{text}, false, 48, "context_window"},
		{"model_context_window_exceeded", nil, false, 0, "context_window"},
		{"content_filter", nil, false, 0, "content_filter"},
	} {
		if got := responseStop(v.parts, v.finish, v.cut, stats, v.ctx); got != v.want {
			t.Errorf("%+v got %q", v, got)
		}
	}
}
func TestChatFinishStored(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(
			w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"answer\"},\"finish_reason\":\"length\"}]}\n\ndata: {\"choices\":[],\"usage\":{\"prompt_tokens\":32,\"completion_tokens\":16}}\n\ndata: [DONE]\n\n",
		)
	}))
	defer mock.Close()
	j := &run{id: "r", thread: thread, assistant: "a", started: now(), changed: make(chan struct{}), contextWindow: 4096}
	msg := M{
		"id":        "a",
		"threadId":  thread,
		"role":      "assistant",
		"createdAt": j.started,
		"metadata":  M{"generationRunId": "r", "bqNativePending": true},
	}
	if e := putMessage(s.db, msg); e != nil {
		t.Fatal(e)
	}
	s.generate(t.Context(), &server{base: mock.URL, id: "demo", ctx: 48}, M{}, j, msg, func() {})
	j.expiry.Stop()
	saved := agentAPI(t, s, "GET", "chat/threads/"+thread+"/messages/a", nil, 200)
	if obj(obj(saved["metadata"])["incomplete"])["reason"] != "context_window" || j.status != "completed" {
		t.Fatal(saved)
	}
}
