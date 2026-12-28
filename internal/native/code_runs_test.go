package native

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBackgroundCodeLifecycle(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	thread, other := queueThread(t, s), queueThread(t, s)
	m := M{
		"background_tool_calls": true,
		"model":                 "local",
		"session_id":            thread,
		"thread_id":             thread,
		"enabled_tools":         []any{"python"},
		"sandbox_level":         "high",
	}
	endpoint := "chat/threads/" + thread + "/code-runs"
	tools, e := desktopTools(s.db, m, false)
	if e != nil || tools["background_task"].source != "background" {
		t.Fatal(tools, e)
	}
	spec := tools["python"]
	if _, e = desktopTools(s.db, m, true); e == nil {
		t.Fatal("scheduled tasks cannot use scratch tools")
	}
	ready := make(chan struct{})
	stopped := make(chan struct{})
	start := func(ctx context.Context, spec toolSpec, arguments M, b int) (string, []M, error) {
		select {
		case <-ctx.Done():
			close(stopped)
			return "", nil, ctx.Err()
		case <-ready:
			return "finished", nil, nil
		}
	}
	launch := func() string {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		deadline, stop := context.WithTimeout(ctx, 40*time.Millisecond)
		defer stop()
		out, detached, e := s.deferredCode(ctx, deadline, m, spec, M{}, 4096, start)
		if e != nil || !detached {
			t.Fatal(out, e)
		}
		var state M
		if json.Unmarshal([]byte(out), &state) != nil || state["status"] != "running" {
			t.Fatal(state)
		}
		return str(state, "id")
	}
	id := launch()
	if !s.codeRunning() || !s.Busy() {
		t.Fatal("missing active work")
	}
	if items := list(agentAPI(t, s, "GET", endpoint, nil, 200)["jobs"]); len(items) != 1 || obj(items[0])["id"] != id {
		t.Fatal(items)
	}
	if _, _, e := s.deferredCode(t.Context(), t.Context(), m, spec, M{}, 4096, start); e == nil {
		t.Fatal("two tasks in one scratch folder")
	}
	agentAPI(t, s, "POST", endpoint, M{"action": "stop", "id": id}, 400)
	agentAPI(t, s, "GET", "chat/threads/"+other+"/code-runs?id="+id, nil, 400)
	remote := WithClientLocation(httptest.NewRequest("GET", "/api/"+endpoint, nil), false, true)
	workspaceCall(t, s, remote, 400)
	task := backgroundSpec(m)
	mismatch := task
	mismatch.revision = "other"
	check := M{"id": id, "action": "check", "wait_seconds": 1}
	if _, _, e := s.backgroundTool(t.Context(), mismatch, check, 1024); e == nil {
		t.Fatal("wrong model")
	}
	close(ready)
	if result, _, e := s.backgroundTool(t.Context(), task, check, 1024); e != nil ||
		!strings.Contains(result, "finished") ||
		!strings.Contains(result, "completed") {
		t.Fatal(result, e)
	}
	if items := agentAPI(t, s, "GET", endpoint, nil, 200); strings.Contains(encode(items), "finished") {
		t.Fatal("list leaked output")
	}
	if out := agentAPI(t, s, "GET", endpoint+"?id="+id, nil, 200); out["result"] != "finished" {
		t.Fatal(out)
	}
	agentAPI(t, s, "POST", endpoint, M{"confirmed": true, "id": id, "action": "clear"}, 200)
	agentAPI(t, s, "GET", endpoint+"?id="+id, nil, 400)
	raw, detached, e := s.deferredCode(t.Context(), t.Context(), m, spec, M{}, 4096, start)
	if e != nil || detached || raw != "finished" || s.codeRunning() {
		t.Fatal(raw, e)
	}
	ready = make(chan struct{})
	id = launch()
	agentAPI(t, s, "POST", endpoint, M{"action": "stop", "id": id, "confirmed": true}, 200)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("not stopped")
	}
	check["id"] = id
	if result, _, e := s.backgroundTool(t.Context(), task, check, 1024); e != nil ||
		!strings.Contains(result, "cancelled") {
		t.Fatal(result, e)
	}
	stopped = make(chan struct{})
	id = launch()
	s.revoke("sandbox")
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("sandbox revocation")
	}
	agentAPI(t, s, "GET", endpoint+"?id="+id, nil, 400)
}

func TestBackgroundCodeCancellation(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	id := queueThread(t, s)
	req := M{"background_tool_calls": true, "thread_id": id}
	spec := toolSpec{name: "terminal", source: "scratch", remote: id}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	_, detached, e := s.deferredCode(
		ctx,
		ctx,
		req,
		spec,
		M{},
		4096,
		func(child context.Context, spec toolSpec, args M, b int) (string, []M, error) {
			cancel()
			<-child.Done()
			close(done)
			return "", nil, child.Err()
		},
	)
	if detached || e == nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("did not stop")
	}
	if s.codeRunning() {
		t.Fatal("foreground cancellation created background run")
	}
}
