package native

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestGoCancelDuringValidation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	for kind, base := range []string{"train/", "train/diffusion/"} {
		key := "llm-preflight"
		if kind == 1 {
			key = "media-preflight"
		}
		request := "train/start-requests/" + key
		done := make(chan error, 1)
		entered := make(chan struct{})
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		go func() {
			_, e := s.admitTraining(ctx, kind, M{"start_request_id": key}, func(c context.Context, _ int, _ M) error {
				close(entered)
				<-c.Done()
				return c.Err()
			})
			done <- e
		}()
		select {
		case <-ctx.Done():
			cancel()
			t.Fatal("validation not entered")
		case <-entered:
		}
		if !s.Busy() {
			cancel()
			t.Fatal("preflight should reserve the trainer")
		}
		if v := agentAPI(t, s, "GET", base+"status", nil, 200); v["start_request_state"] != "pending" ||
			v["start_request_id"] != key {
			cancel()
			t.Fatal(v)
		}
		if v := agentAPI(t, s, "GET", request, nil, 200); v["state"] != "pending" {
			cancel()
			t.Fatal(v)
		}
		agentAPI(t, s, "POST", base+"start", M{"start_request_id": "other"}, 400)
		if v := agentAPI(t, s, "POST", request+"/cancel", M{}, 200); v["state"] != "rejected" {
			cancel()
			t.Fatal(v)
		}
		if e := <-done; e == nil || errors.Is(e, context.DeadlineExceeded) || !strings.Contains(e.Error(), "取消") {
			cancel()
			t.Fatal(e)
		}
		cancel()
		if v := agentAPI(t, s, "GET", request, nil, 200); v["state"] != "rejected" || s.Busy() {
			t.Fatal(v)
		}
		if n := num(agentAPI(t, s, "GET", base+"runs", nil, 200), "total"); n > 0 {
			t.Fatal("created a run after cancellation")
		}
	}
}
