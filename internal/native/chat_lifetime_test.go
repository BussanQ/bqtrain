package native

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestViewerGrace(t *testing.T) {
	for _, grace := range []time.Duration{-1, 0, 60 * time.Millisecond} {
		ctx, cancel := context.WithCancel(t.Context())
		var v runViewers
		v.start(cancel, grace)
		a, b := v.subscribe(), v.subscribe()
		a()
		a()
		if ctx.Err() != nil {
			t.Fatal("cancelled while second viewer active")
		}
		b()
		if grace > 0 {
			reopen := v.subscribe()
			time.Sleep(100 * time.Millisecond)
			if ctx.Err() != nil {
				t.Fatal("cancelled on reconnect")
			}
			reopen()
		}
		if grace < 0 {
			time.Sleep(30 * time.Millisecond)
			if ctx.Err() != nil {
				t.Fatal("background chat cancelled")
			}
		} else {
			select {
			case <-ctx.Done():
			case <-time.After(time.Second):
				t.Fatal("last viewer did not cancel")
			}
		}
		v.finish()
		cancel()
	}
}
func TestViewerPolicy(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	model := &server{}
	endpoint := "parent-" + id
	grace := func(input M) time.Duration { return s.chatGrace(model, input, id, endpoint) }
	if grace(nil) != -1 {
		t.Fatal("default local generation must continue")
	}
	agentAPI(t, s, "PUT", "chat/settings", M{"continueOnClose": false}, 200)
	if grace(nil) != time.Minute {
		t.Fatal("grace period not configured")
	}
	if grace(M{"enabled_tools": []any{"browser"}}) != 0 || grace(M{"computer_session": "token"}) != 0 {
		t.Fatal("interactive task outlives tab")
	}
	model.external = &connection{}
	if grace(nil) != 0 {
		t.Fatal("external task outlives tab")
	}
	model.external = nil
	if _, e := s.db.Exec("UPDATE chat_messages SET attachments_json='[{}]' WHERE id=?", endpoint); e != nil {
		t.Fatal(e)
	}
	if grace(nil) != 0 {
		t.Fatal("attachments outlive tab")
	}
}
func TestViewerDisconnect(t *testing.T) {
	s := testService(t)
	started := make(chan struct{})
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("model kept running")
		}
	}))
	defer remote.Close()
	s.models = []*server{{base: remote.URL, id: "tiny"}}
	id := queueThread(t, s)
	if e := putMessage(s.db, M{"id": "u", "role": "user", "threadId": id, "createdAt": now(), "content": []M{{"type": "text", "text": "test"}}, "attachments": []M{{"name": "test.txt"}}}); e != nil {
		t.Fatal(e)
	}
	const base = "inference/chat-runs"
	run := agentAPI(
		t,
		s,
		"POST",
		base,
		M{
			"threadId":           id,
			"userMessageId":      "u",
			"runId":              "watch",
			"assistantMessageId": "a",
			"requestPayload":     M{"model": "tiny", "messages": []M{{"role": "user", "content": "hi"}}},
		},
		200,
	)
	if run["status"] != "running" {
		t.Fatal(run)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("model never started")
	}
	s.mu.Lock()
	job := s.runs["watch"]
	s.mu.Unlock()
	var flows sync.WaitGroup
	attach := func(n int) context.CancelFunc {
		ctx, cancel := context.WithCancel(t.Context())
		flows.Go(func() {
			recorder := httptest.NewRecorder()
			r := httptest.NewRequestWithContext(ctx, "GET", "/api/"+base+"/watch/events", nil)
			s.Handle(recorder, r)
		})
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			job.viewers.Lock()
			got := job.viewers.listeners
			job.viewers.Unlock()
			if got == n {
				return cancel
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
		t.Fatal("viewer did not attach")
		return nil
	}
	a, b := attach(1), attach(2)
	a()
	if agentAPI(t, s, "GET", base+"/watch", nil, 200)["status"] != "running" {
		t.Fatal("premature cancellation")
	}
	b()
	flows.Wait()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if agentAPI(t, s, "GET", base+"/watch", nil, 200)["status"] == "cancelled" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("model request still active")
}
