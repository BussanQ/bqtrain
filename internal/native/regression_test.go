package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func TestReleaseRefresh(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	// Wait for just the release workers below, never the lifetime idle loop.
	workspace := testService(t)
	s := &Service{ctx: t.Context(), root: workspace.root, db: workspace.db}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	s.fetchLatest = func(ctx context.Context) (studio.Release, error) {
		switch calls.Add(1) {
		case 1:
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return studio.Release{}, ctx.Err()
			}
			return studio.Release{Tag: "b100"}, nil
		case 2:
			return studio.Release{Tag: "b200"}, nil
		default:
			return studio.Release{}, errors.New("extra fetch")
		}
	}
	check := func(suffix string) string {
		v, e := s.engine(httptest.NewRequest("GET", "/api/llama/update-status"+suffix, nil), "llama/update-status", nil)
		if e != nil {
			t.Error(e)
			return ""
		}
		return str(obj(v), "latest_tag")
	}
	initial := make(chan string, 1)
	go func() { initial <- check("") }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("first GET skipped check")
	}
	backend := make(chan error, 1)
	go func() {
		_, e := s.engine(httptest.NewRequest("GET", "/api/llama/backend", nil), "llama/backend", nil)
		backend <- e
	}()
	select {
	case e := <-backend:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("backend blocked by network")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := s.checkRelease(ctx, false); !errors.Is(e, context.Canceled) || calls.Load() != 1 {
		t.Fatal("did not join pending lookup")
	}
	if check("?force_refresh=true") != "b200" {
		t.Fatal("force ignored")
	}
	select {
	case v := <-initial:
		if v != "b200" {
			t.Fatal(v)
		}
	case <-time.After(time.Second):
		t.Fatal("initial waiter stuck after refresh")
	}
	close(release)
	s.wg.Wait()
	if check("") != "b200" || calls.Load() != 2 {
		t.Fatal("late result overwrote refresh")
	}
}

func TestNumericArguments(t *testing.T) {
	s := testService(t)
	var m M
	if e := json.Unmarshal([]byte(`{"engine_seed":1234567,"cache_ram":1048576,"reasoning_budget":2147483647,"max_seq_length":1234567,"llama_extra_args":["--seed","-1","--threads","-1","--prio","-1","--lora-scaled","/tmp/a.gguf","-0.25"]}`), &m); e != nil {
		t.Fatal(e)
	}
	a, e := s.arguments(&server{}, m)
	if e != nil {
		t.Fatal(e)
	}
	for _, flag := range []string{"--seed 1234567", "--ctx-size 1234567", "--cache-ram 1048576", "--reasoning-budget 2147483647", "--seed -1", "--threads -1", "--prio -1", "--lora-scaled /tmp/a.gguf -0.25"} {
		if !strings.Contains(strings.Join(a, " "), flag) {
			t.Fatal(flag, a)
		}
	}
	for _, bad := range []M{{"engine_seed": 1.5}, {"engine_seed": "1234"}, {"n_batch": -1}, {"n_parallel": 0}, {"cache_ram": 1048577}, {"reasoning_budget": 2147483648}, {"gpu_ids": []any{1.3}}, {"gpu_ids": []any{1.0, 1.0}}, {"tensor_split": []any{0.0, 0.0}}, {"n_ubatch": 20, "n_batch": 10}, {"cache_ram": "--host"}, {"llama_extra_args": "--seed -1"}} {
		if _, e := s.arguments(&server{}, bad); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	for _, bad := range [][]any{{"--seed", "-2"}, {"--seed", "1.2"}, {"--seed", "1e3"}, {"--seed", "-1\n--port"}, {"--top-p", "1.5"}, {"--temp", "NaN"}, {"--threads", "--host"}, {"--seed", "-1", "--port", "3000"}, {"--lora-scaled", "/tmp/a.gguf", "--host"}} {
		if _, e := s.arguments(&server{}, M{"llama_extra_args": bad}); e == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestToolBoundary(t *testing.T) {
	s := testService(t)
	if _, err := s.inference(httptest.NewRecorder(), httptest.NewRequest("POST", "/api/inference/tool-confirm", nil), "inference/tool-confirm", M{"permission_mode": "full", "decision": "allow"}, nil); err == nil || err == pass {
		t.Fatal("accepted full-access approval")
	}
	s.cfg.Tools = true
	var count atomic.Int32
	s.ToolClient = func(context.Context) (*studio.Client, error) { count.Add(1); return nil, errors.New("no service") }
	for _, bad := range []M{{"permission_mode": "full"}, {"bypass_permissions": true}, {"sandbox_level": "low"}, {"enabled_tools": []any{"unlisted"}}, {"enabled_tools": []any{}}, {"mcp_enabled": true}, {"mcp_enabled": true, "mcp_server_ids": []any{""}}, {"disable_sandbox": true}} {
		bad["stream"] = true
		if bad["enabled_tools"] == nil {
			bad["enabled_tools"] = []any{"terminal"}
		}
		if _, e := s.toolCompletion(t.Context(), &server{}, bad); e == nil || count.Load() != 0 {
			t.Fatal(bad)
		}
	}
}

func TestToolHistory(t *testing.T) {
	var parts []M
	for _, event := range []M{
		{"type": "tool_start", "tool_name": "search_knowledge_base", "tool_call_id": "call", "approval_id": "approval", "awaiting_confirmation": true},
		{"type": "tool_approved", "approval_id": "approval"},
		{"type": "tool_args", "tool_call_id": "call", "delta": `{"id":9007199254740993}`},
		{"type": "tool_end", "tool_call_id": "call", "result": "answer\n__RAG_SOURCES__:" + `[{"filename":"fixture","text":"source"}]`},
	} {
		if !recordTool(&parts, M{"_toolEvent": event}) {
			t.Fatal(event)
		}
	}
	if len(parts) != 1 || parts[0]["pending"] != false || parts[0]["result"] != "answer" || parts[0]["argsText"] != `{"id":9007199254740993}` || parts[0]["sources"] == nil {
		t.Fatal(parts)
	}
}
