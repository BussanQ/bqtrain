package native

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/desktopctl"
)

type fixtureWindow struct {
	current desktopctl.Window
	corner  atomic.Bool
	events  []desktopctl.Event
	frames  int
}

func (f *fixtureWindow) Corner() bool { return f.corner.Load() }
func (f *fixtureWindow) Permissions(string) desktopctl.Status {
	return desktopctl.Status{Available: true, Screen: true, Input: true}
}
func (f *fixtureWindow) Windows(context.Context) ([]desktopctl.Window, error) {
	return []desktopctl.Window{f.current}, nil
}
func (f *fixtureWindow) Perform(_ context.Context, _ desktopctl.Window, ev desktopctl.Event) error {
	f.events = append(f.events, ev)
	return nil
}
func (f *fixtureWindow) Capture(context.Context, desktopctl.Window) ([]byte, error) {
	f.frames++
	var buf bytes.Buffer
	err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 800, 600)))
	return buf.Bytes(), err
}
func computerFixture(t *testing.T) (*Service, *fixtureWindow, context.Context, M) {
	t.Helper()
	s := testService(t)
	s.cfg.Tools = true
	window := desktopctl.Window{
		ID:     445,
		PID:    321,
		App:    "sample.editor",
		Name:   "Mock editor",
		Title:  "Do not share the title",
		Width:  800,
		Height: 600,
	}
	driver := &fixtureWindow{current: window}
	s.computer.driver = driver
	ctx := WithClientLocation(httptest.NewRequestWithContext(t.Context(), "GET", "/", nil), true, false).Context()
	thread := queueThread(t, s)
	settings := M{"enabled": true, "coordinates": "auto", "allowed": []any{"sample.editor"}, "confirmed": true}
	computerRequest(t, s, ctx, "PUT", "settings", settings)
	return s, driver, ctx, M{
		"id":        window.ID,
		"pid":       window.PID,
		"app":       window.App,
		"model":     "qwen-vision",
		"thread":    thread,
		"input":     true,
		"confirmed": true,
	}
}
func computerRequest(t *testing.T, s *Service, ctx context.Context, method, action string, m M) M {
	t.Helper()
	r := httptest.NewRequestWithContext(ctx, method, "/api/computer/"+action, strings.NewReader(encode(m)))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	if !s.Handle(w, r) || w.Code != 200 {
		t.Fatalf("%s %s %d %s", method, action, w.Code, w.Body)
	}
	var out M
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	return out
}
func fixtureTurn(m, grant M) M {
	return M{
		"model":              m["model"],
		"thread_id":          m["thread"],
		"provider_id":        m["provider"],
		"session_id":         m["thread"],
		"enabled_tools":      []any{"computer"},
		"computer_session":   grant["token"],
		"stream":             true,
		"share_tool_results": true,
		"permission_mode":    "auto",
		"messages":           []any{M{"role": "user", "content": "test"}},
	}
}
func TestComputerWindow(t *testing.T) {
	s, f, ctx, m := computerFixture(t)
	local := &server{vision: true, tools: true, id: "qwen-vision"}
	for _, remote := range []bool{true, false} {
		r := WithClientLocation(httptest.NewRequest("POST", "/", nil), remote, remote)
		for _, k := range []string{"grant", "permission", "windows", "resume"} {
			if _, e := s.computerHTTP(r, k, m); e != noAccess {
				t.Fatal("untrusted client", e)
			}
		}
	}
	grant := computerRequest(t, s, ctx, "POST", "grant", m)
	payload := fixtureTurn(m, grant)
	if _, e := desktopTools(s.db, payload, true); e == nil {
		t.Fatal("scheduled")
	}
	for _, k := range []string{"computer_session", "model", "thread_id", "provider_id"} {
		altered := maps.Clone(payload)
		altered[k] = "different"
		if _, _, _, e := s.windowTurn(ctx, local, altered); e == nil {
			t.Fatal("grant accepted after changing", k)
		}
	}
	if _, _, _, e := s.windowTurn(t.Context(), local, payload); e == nil {
		t.Fatal("missing desktop context")
	}
	child, turn, finish, e := s.windowTurn(ctx, local, payload)
	if e != nil {
		t.Fatal(e)
	}
	defer finish()
	if !turn.session.trusted || turn.session.coordinates != "grid" {
		t.Fatal("trust and coordinates")
	}
	click := M{"action": "click", "x": 500, "y": 500}
	if _, _, e = turn.invoke(child, click); e == nil {
		t.Fatal("input before frame")
	}
	shot := M{"action": "screenshot"}
	if _, frame, e := turn.invoke(child, shot); e != nil || !strings.Contains(encode(frame), "image/jpeg") {
		t.Fatal("missing frame", e)
	}
	if _, _, e = turn.invoke(child, M{"action": "click", "x": 1001, "y": 0}); e == nil {
		t.Fatal("out of bounds")
	}
	if _, _, e = turn.invoke(child, click); e != nil || len(f.events) != 1 || f.events[0].X != 400 ||
		f.events[0].Y != 300 {
		t.Fatal(f.events, e)
	}
	if _, _, e = turn.invoke(child, click); e == nil {
		t.Fatal("stale frame")
	}
	if _, _, e = turn.invoke(child, shot); e != nil {
		t.Fatal(e)
	}
	f.current.Width++
	if _, _, e = turn.invoke(child, click); e == nil {
		t.Fatal("resized window")
	}
	f.current.PID++
	if _, _, e = turn.invoke(child, shot); e == nil {
		t.Fatal("window reused")
	}
	f.current.PID--
	f.corner.Store(true)
	select {
	case <-child.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("corner stop")
	}
	finish()
	if _, _, _, e = s.windowTurn(ctx, local, payload); e == nil {
		t.Fatal("replay")
	}
	r := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
	if _, e = s.computerHTTP(r, "resume", m); e == nil {
		t.Fatal("resume while in corner")
	}
	f.corner.Store(false)
	computerRequest(t, s, ctx, "POST", "resume", M{"confirmed": true})
	m["input"] = false
	payload = fixtureTurn(m, computerRequest(t, s, ctx, "POST", "grant", m))
	child, turn, finish, e = s.windowTurn(ctx, local, payload)
	if e != nil {
		t.Fatal(e)
	}
	defer finish()
	if _, _, e = turn.invoke(child, shot); e != nil {
		t.Fatal(e)
	}
	if _, _, e = turn.invoke(child, click); e == nil {
		t.Fatal("read only")
	}
	computerRequest(
		t,
		s,
		ctx,
		"PUT",
		"settings",
		M{"enabled": true, "coordinates": "pixels", "blocked": []any{f.current.Name}},
	)
	if child.Err() == nil {
		t.Fatal("settings revocation")
	}
	if rows := computerRequest(t, s, ctx, "POST", "windows", M{}); len(list(rows["windows"])) != 0 {
		t.Fatal("blocked app")
	}
	if _, e = s.computerHTTP(r, "grant", m); e == nil {
		t.Fatal("denied window")
	}
}
func TestComputerAgentFrames(t *testing.T) {
	s, f, ctx, m := computerFixture(t)
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload M
		if e := json.NewDecoder(r.Body).Decode(&payload); e != nil {
			t.Error(e)
			return
		}
		seq := calls.Add(1)
		raw := encode(payload)
		if strings.Contains(raw, "Do not share") || strings.Contains(raw, "computer_session") ||
			strings.Contains(raw, "sample.editor") {
			t.Error("private data")
		}
		if strings.Contains(raw, "data:image/jpeg;base64,") != (seq == 2) {
			t.Error("incorrect frame lifetime", seq)
		}
		if seq == 3 {
			fmt.Fprint(
				w,
				`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"done"}]}]}`,
			)
			return
		}
		args := M{"action": "screenshot", "reason": "check"}
		if seq == 2 {
			args = M{"action": "click", "x": 100, "y": 200, "reason": "select file"}
		}
		fmt.Fprint(
			w,
			encode(
				M{
					"status": "completed",
					"output": []M{
						{
							"type":      "function_call",
							"call_id":   fmt.Sprintf("call%d", seq),
							"name":      "computer",
							"arguments": encode(args),
						},
					},
				},
			),
		)
	}))
	defer mock.Close()
	p := agentAPI(
		t,
		s,
		"POST",
		"providers/",
		M{"provider_type": "custom", "api_type": "responses", "base_url": mock.URL, "display_name": "fixture"},
		200,
	)
	m["provider"] = p["id"]
	m["version"] = p["updated_at"]
	srv, e := s.externalServer(str(p, "id"), str(m, "model"))
	if e != nil {
		t.Fatal(e)
	}
	grant := computerRequest(t, s, ctx, "POST", "grant", m)
	payload := fixtureTurn(m, grant)
	approved := 0
	answer, _, err := s.agentLoop(ctx, srv, payload, nil, func(chunk M) error {
		if strings.Contains(encode(chunk), "image/jpeg") || strings.Contains(encode(chunk), str(grant, "token")) {
			t.Fatal("screenshot or token in history")
		}
		if chunk["type"] != "tool_start" {
			return nil
		}
		if chunk["approval_id"] == nil {
			t.Fatal("provider skipped consent")
		}
		confirmation := M{"session_id": m["thread"], "decision": "allow", "approval_id": chunk["approval_id"]}
		if _, err := s.confirmTool("inference/tool-confirm", confirmation); err == nil {
			t.Fatal("web approval")
		}
		approved++
		_, err := s.confirmToolAt("inference/tool-confirm", confirmation, true)
		return err
	})
	if err != nil || answer["content"] != "done" || approved != 2 || f.frames != 1 || len(f.events) != 1 {
		t.Fatalf(
			"answer=%v approvals=%d frames=%d events=%d requests=%d error=%v",
			answer,
			approved,
			f.frames,
			len(f.events),
			calls.Load(),
			err,
		)
	}
}
