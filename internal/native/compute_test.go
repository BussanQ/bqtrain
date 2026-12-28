package native

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestComputeReservation(t *testing.T) {
	p := new(computePool)
	stop, e := p.reserve(t.Context(), "inference", false, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		release, e := p.reserve(ctx, "train", true, true, cancel)
		if e == nil {
			release()
		}
		result <- e
	}()
	until := time.Now().Add(time.Second)
	for len(p.snapshot()) < 2 && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	items := p.snapshot()
	if len(items) != 2 || items[1]["queued"] != true || items[1]["kind"] != "train" {
		t.Fatal(items)
	}
	if _, e = p.reserve(t.Context(), "inference", false, false, nil); e == nil {
		t.Fatal("reader jumped ahead of pending writer")
	}
	if e = p.cancelJob(str(items[1], "id")); e != nil {
		t.Fatal(e)
	}
	if e = <-result; !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	stop()
	first, e := p.reserve(t.Context(), "export", true, false, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = p.reserve(t.Context(), "embedding", false, false, nil); e == nil {
		t.Fatal("overlap")
	}
	first()
	if len(p.snapshot()) != 0 {
		t.Fatal("lease leak")
	}
}

func TestComputeEviction(t *testing.T) {
	s := testService(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := &server{file: "a.gguf", pid: 5, estimated: 1024, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.models = []*server{srv}
	s.mu.Unlock()
	if s.resourcePlan(nil)["reclaim_bytes"] != int64(1024) {
		t.Fatal("bad estimate")
	}
	plan := []any{M{"id": srv.publicID(), "pid": float64(4)}}
	if s.retireIdle(t.Context(), plan) == nil || ctx.Err() != nil {
		t.Fatal("old PID approved")
	}
	plan[0].(M)["pid"] = float64(5)
	s.mu.Lock()
	s.active["request"] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	if s.retireIdle(t.Context(), plan) == nil || ctx.Err() != nil {
		t.Fatal("busy server retired")
	}
	s.releaseGeneration("request")
	close(srv.done)
	if e := s.retireIdle(t.Context(), plan); e != nil || ctx.Err() == nil {
		t.Fatalf("server not stopped: %v", e)
	}
}
