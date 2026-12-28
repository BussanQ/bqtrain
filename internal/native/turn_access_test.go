package native

import (
	"context"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func personalFixture(t *testing.T) (*Service, *server, M, context.Context) {
	t.Helper()
	s := testService(t)
	s.cfg.Tools = true
	thread := queueThread(t, s)
	model := &server{id: "tiny", alias: "tiny", tools: true}
	s.models = []*server{model}
	req := M{
		"stream":          true,
		"model":           model.id,
		"session_id":      thread,
		"thread_id":       thread,
		"user_message_id": "user",
		"enable_tools":    true,
		"native_tools":    true,
		"permission_mode": "ask",
		"sandbox_level":   "high",
		"enabled_tools":   []any{"list_files"},
		"messages":        []any{M{"role": "user", "content": "look"}},
	}
	ctx := WithClientLocation(httptest.NewRequestWithContext(t.Context(), "POST", "/", nil), true, false).Context()
	return s, model, req, ctx
}

func TestPersonalTurnScope(t *testing.T) {
	s, model, req, ctx := personalFixture(t)
	t.Setenv("BQTRAIN_HOST_TOOLS", "")
	yes := func() bool { return true }
	grant := func() string {
		t.Helper()
		res, e := s.GrantPersonalTurn(ctx, "automatic", req, yes)
		if e != nil {
			t.Fatal(e)
		}
		return str(res, "token")
	}
	for _, mode := range []string{"", "host", "low", "full", "software"} {
		if _, e := s.GrantPersonalTurn(ctx, mode, req, yes); e == nil {
			t.Fatal(mode)
		}
	}
	for _, fields := range []M{{"computer_session": "fake"}, {"background_tool_calls": true}, {"enabled_tools": []any{"computer"}}, {"provider_id": "remote"}, {"permission_mode": "full"}, {"sandbox_level": "low"}, {"messages": []any{}}} {
		changed := maps.Clone(req)
		maps.Copy(changed, fields)
		if _, e := s.GrantPersonalTurn(ctx, "automatic", changed, yes); e == nil {
			t.Fatal(fields)
		}
	}
	if _, e := s.GrantPersonalTurn(ctx, "automatic", req, func() bool { return false }); e == nil {
		t.Fatal("declined")
	}
	if _, e := s.GrantPersonalTurn(ctx, "automatic", req, func() bool { s.revoke("sandbox"); return true }); e == nil {
		t.Fatal("changed while confirming")
	}
	for _, bad := range []context.Context{t.Context(), context.WithValue(ctx, locationKey{}, clientLocation{Desktop: true, Remote: true}), context.WithValue(ctx, limitedRemoteKey{}, true)} {
		if _, e := s.GrantPersonalTurn(bad, "automatic", req, yes); e == nil {
			t.Fatal("invalid session")
		}
	}
	for key, v := range (M{"thread_id": "other", "model": "alias", "user_message_id": "other", "enabled_tools": []any{"web_search"}, "messages": []any{M{"role": "user", "content": "changed"}}, "max_tool_calls_per_message": 100}) {
		changed := maps.Clone(req)
		changed[key] = v
		if _, e := s.consumePersonalTurn(ctx, grant(), model, changed); e == nil {
			t.Fatal(key)
		}
	}
	if _, e := s.consumePersonalTurn(ctx, grant(), &server{id: model.id, tools: true}, req); e == nil {
		t.Fatal("reloaded instance")
	}
	token := grant()
	s.revoke("threads/" + str(req, "thread_id"))
	if _, e := s.consumePersonalTurn(ctx, token, model, req); e == nil {
		t.Fatal("revoked")
	}
	token = grant()
	s.agent.Lock()
	expired := s.agent.permits[token]
	expired.expires = time.Now().Add(-time.Second)
	s.agent.permits[token] = expired
	s.agent.Unlock()
	if _, e := s.consumePersonalTurn(ctx, token, model, req); e == nil {
		t.Fatal("expired")
	}
	token = grant()
	if v, e := s.consumePersonalTurn(ctx, token, model, req); e != nil || v.mode != "automatic" {
		t.Fatal(e)
	}
	if _, e := s.consumePersonalTurn(ctx, token, model, req); e == nil {
		t.Fatal("replay")
	}
	req["enabled_tools"] = []any{"python"}
	if _, e := s.GrantPersonalTurn(ctx, "full", req, yes); e == nil {
		t.Fatal("host without operator opt-in")
	}
	t.Setenv("BQTRAIN_HOST_TOOLS", "1")
	for _, mode := range []string{"full", "software"} {
		res, e := s.GrantPersonalTurn(ctx, mode, req, yes)
		if e != nil {
			t.Fatal(e)
		}
		v, e := s.consumePersonalTurn(ctx, str(res, "token"), model, req)
		if e != nil || v.mode != mode {
			t.Fatal(mode, e)
		}
	}
}

func TestPersonalTurnApproval(t *testing.T) {
	for _, mode := range []string{"automatic", "software", "full"} {
		for _, spec := range []toolSpec{{source: "computer"}, {source: "plan"}, {source: "question"}, {name: "project_write"}, {name: "trusted_write"}, {source: "bqm-ask"}} {
			if !turnApproval(mode, spec, true) {
				t.Fatal(mode, spec)
			}
		}
		if turnApproval(mode, toolSpec{source: "scratch", name: "terminal"}, true) != (mode == "software") {
			t.Fatal(mode)
		}
	}
	s, srv, m, _ := personalFixture(t)
	login, cancel := context.WithCancel(t.Context())
	defer cancel()
	current := WithLoginLifetime(httptest.NewRequest("POST", "/", nil), login).Context()
	other := WithLoginLifetime(httptest.NewRequest("POST", "/", nil), t.Context()).Context()
	res, e := s.GrantPersonalTurn(current, "automatic", m, func() bool { return true })
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.consumePersonalTurn(other, str(res, "token"), srv, m); e == nil {
		t.Fatal("another session")
	}
	res, e = s.GrantPersonalTurn(current, "automatic", m, func() bool { return true })
	if e != nil {
		t.Fatal(e)
	}
	permit, e := s.consumePersonalTurn(current, str(res, "token"), srv, m)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.WithValue(current, personalTurnKey{}, permit)
	reply, e := s.approve(ctx, M{}, "chat", true, false, func(start M) error {
		data := M{"session_id": "chat", "approval_id": start["approval_id"], "decision": "allow"}
		if _, e := s.confirmToolSession(other, "inference/tool-confirm", data, false); e == nil {
			t.Fatal("cross-session approval")
		}
		_, e := s.confirmToolSession(current, "inference/tool-confirm", data, false)
		return e
	})
	if e != nil || !reply.allowed {
		t.Fatal(e)
	}
	cancel()
	if _, e := s.GrantPersonalTurn(current, "automatic", m, func() bool { return true }); e == nil {
		t.Fatal("logged out")
	}
}

// Use a synthetic stream and no real code tools, files or model processes.
func TestPersonalTurnLogout(t *testing.T) {
	s, srv, req, _ := personalFixture(t)
	received := make(chan string, 1)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- string(body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("model still running")
		}
	}))
	defer stub.Close()
	srv.base = stub.URL
	if e := putMessage(s.db, M{"id": "user", "role": "user", "threadId": req["thread_id"], "createdAt": now(), "content": []M{{"type": "text", "text": "look"}}}); e != nil {
		t.Fatal(e)
	}
	login, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := WithLoginLifetime(httptest.NewRequest("POST", "/api/inference/chat-runs", nil), login)
	result, e := s.GrantPersonalTurn(r.Context(), "automatic", req, func() bool { return true })
	if e != nil {
		t.Fatal(e)
	}
	token := str(result, "token")
	payload := M{
		"runId":              "turn",
		"threadId":           req["thread_id"],
		"userMessageId":      "user",
		"assistantMessageId": "answer",
		"turnPermit":         token,
		"requestPayload":     req,
	}
	if _, e = s.chat(httptest.NewRecorder(), r, "inference/chat-runs", payload); e != nil {
		t.Fatal(e)
	}
	select {
	case body := <-received:
		if strings.Contains(body, token) || strings.Contains(body, "turnPermit") {
			t.Fatal("permit disclosed to engine")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing engine request")
	}
	s.mu.Lock()
	job := s.runs["turn"]
	s.mu.Unlock()
	if job.personalLogin != login.Done() || job.viewers.grace != 0 {
		t.Fatal("viewer not linked")
	}
	if _, e = s.chat(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), "inference/chat-runs/turn/events", nil); e == nil {
		t.Fatal("unauthorized subscription")
	}
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		active := s.active["turn"] != nil
		s.mu.Unlock()
		if !active {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("logout failed to cancel turn")
}
