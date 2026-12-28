package native

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestChatStatsSnapshots(t *testing.T) {
	var stats chatStats
	for _, frame := range []M{
		{"timings": M{"prompt_n": 180, "cache_n": 20, "predicted_n": 10, "predicted_per_second": 35}},
		{"timings": M{"predicted_n": 101, "predicted_ms": 2000, "predicted_per_second": 50}},
		{"usage": M{"completion_tokens": 101}},
		{"usage": M{"prompt_tokens": 200}},
		{"usage": M{"completion_tokens": 0, "prompt_tokens": nil}, "timings": M{"predicted_n": 0, "predicted_ms": 0}},
		{"timings": M{"predicted_per_second": math.Inf(1)}},
	} {
		stats.observe(frame, "")
	}
	if stats != (chatStats{tokens: 101, input: 200, cached: 20, ms: 2000, rate: 50}) {
		t.Fatal(stats)
	}
	statsWithTools := stats
	statsWithTools.observe(
		M{
			"id":      "chatcmpl-external-tools",
			"usage":   M{"completion_tokens": 142},
			"timings": M{"predicted_n": 101, "predicted_ms": 2000, "predicted_per_second": 50},
		},
		"",
	)
	if statsWithTools.tokens != 142 || statsWithTools.rate != 0 {
		t.Fatal(statsWithTools)
	}
	for engine, want := range map[string]float64{"llama.cpp": 50, "mlx-lm": 50.5, "external": 0} {
		var derived chatStats
		derived.observe(M{"timings": M{"predicted_n": 101, "predicted_ms": 2000}}, engine)
		if derived.rate != want || derived.estimated != (want > 0) {
			t.Fatal(engine, derived)
		}
	}
	var mlx chatStats
	mlx.observe(
		M{"usage": M{"completion_tokens": 101}, "timings": M{"predicted_ms": 2000, "predicted_per_second": 50.5}},
		"",
	)
	if mlx.rate != 50.5 || mlx.tokens != 101 {
		t.Fatal(mlx)
	}
	for _, invalid := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		var bad chatStats
		bad.observe(M{"timings": M{"predicted_n": 101, "predicted_ms": invalid, "predicted_per_second": 50}}, "")
		if bad.ms != 0 || bad.rate != 0 {
			t.Fatal(bad)
		}
	}
	if mixed := stats.plus(chatStats{tokens: 9}); mixed.rate != 0 || mixed.tokens != 110 || mixed.partial {
		t.Fatal(mixed)
	}
	if mixed := stats.plus(chatStats{}); mixed.rate != 0 || !mixed.partial {
		t.Fatal(mixed)
	}
}

func TestChatStatsReopen(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		s, err := New(t.Context(), root, hostenv.Config{}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := putThread(s.db, M{"id": "t", "title": "test", "modelType": "base", "createdAt": 1}); err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		if json.NewDecoder(r.Body).Decode(&req) != nil || req["timings_per_token"] != true ||
			obj(req["stream_options"])["include_usage"] != true {
			t.Error("missing internal telemetry", req)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"role":"assistant","content":" "}}]}

data: {"type":"status","content":"waiting"}

data: {"choices":[{"delta":{"reasoning_content":"思考"}}]}

data: {"choices":[{"delta":{"content":"回复"}}],"timings":{"predicted_n":101,"predicted_ms":2000,"predicted_per_second":50}}

data: {"choices":[],"usage":{"prompt_tokens":200}}

data: {"choices":[],"usage":{"completion_tokens":0}}

data: [DONE]

`)
	}))
	defer mock.Close()
	j := &run{id: "r", thread: "t", assistant: "a", started: now() - 3500, changed: make(chan struct{})}
	msg := M{
		"id":        "a",
		"threadId":  "t",
		"role":      "assistant",
		"createdAt": j.started,
		"metadata":  M{"generationRunId": "r", "bqNativePending": true},
	}
	if err := putMessage(s.db, msg); err != nil {
		t.Fatal(err)
	}
	s.generate(t.Context(), &server{base: mock.URL, id: "demo"}, M{}, j, msg, func() {})
	j.expiry.Stop()
	var ev M
	if len(j.events) != 7 || json.Unmarshal([]byte(j.events[2]), &ev) != nil {
		t.Fatal(j.events)
	}
	s.Close()
	s = open()
	defer s.Close()
	saved, err := one(s.db, messages+" AND id=?", "t", "a")
	if err != nil {
		t.Fatal(err)
	}
	meta := obj(saved["metadata"])
	bq := obj(meta["bq"])
	if meta["generationSettled"] != true || num(bq, "tokens") != 101 || num(bq, "input") != 200 ||
		num(bq, "decodeTps") != 50 ||
		num(bq, "decodeMs") != 2000 ||
		int64(num(bq, "firstMs")) != int64(num(ev, "createdAt"))-j.started ||
		int64(num(bq, "elapsed")) != j.ended-j.started {
		t.Fatal(saved, j.events)
	}
	if got := publicCompletion(M{"timings": M{"predicted_per_second": 50}}, "demo", true); got["timings"] != nil {
		t.Fatal(got)
	}
}

func TestChatStatsToolRounds(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	if _, err := s.db.Exec(`INSERT INTO bq_connectors(id,config) VALUES('search','{"is_enabled":true}')`); err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		if json.NewDecoder(r.Body).Decode(&req) != nil || obj(req["stream_options"])["include_usage"] != true {
			t.Error(req)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n, ms, rate := 21, 1000, 20
		delta, finish := M{
			"tool_calls": []M{
				{"index": 0, "id": "test", "function": M{"name": "web_search", "arguments": `{"query":"demo"}`}},
			},
		}, "tool_calls"
		if len(list(req["messages"])) > 1 {
			n, ms, rate = 121, 2000, 60
			delta, finish = M{"content": "done"}, "stop"
		}
		for _, chunk := range []M{
			{"choices": []M{{"delta": delta, "finish_reason": finish}}, "timings": M{"predicted_n": n, "predicted_ms": ms, "predicted_per_second": rate}},
			{"usage": M{"completion_tokens": n}},
			{"usage": M{"prompt_tokens": 200}},
		} {
			fmt.Fprintf(w, "data: %s\n\n", encode(chunk))
		}
		io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer mock.Close()
	var got chatStats
	summaries := 0
	payload := M{
		"session_id":    "synthetic",
		"stream":        true,
		"enabled_tools": []any{"web_search"},
		"messages":      []any{M{"role": "user", "content": "demo"}},
	}
	_, usage, err := s.agentLoop(t.Context(), &server{base: mock.URL, tools: true}, payload, nil, func(chunk M) error {
		if chunk["type"] == "tool_start" {
			_, err := s.confirmTool(
				"inference/tool-confirm",
				M{"session_id": "synthetic", "approval_id": chunk["approval_id"], "decision": "deny"},
			)
			return err
		}
		if chunk["type"] == "bq_tool_usage" {
			summaries++
		}
		got.observe(chunk, "")
		return nil
	})
	if err != nil || summaries != 2 || num(usage, "completion_tokens") != 142 || got.tokens != 142 || got.ms != 3000 ||
		math.Abs(got.rate-140.0/3) > 1e-8 {
		t.Fatal(err, usage, got, summaries)
	}
	for _, enabled := range []bool{false, true} {
		c := connection{config: M{"api_type": "chat_completions", "request_usage": enabled}}
		req, err := c.toolPayload(payload)
		if err != nil || (req["stream_options"] != nil) != enabled || req["timings_per_token"] != nil {
			t.Fatal(req, err)
		}
	}
}

func TestChatStatsPromptAndDraft(t *testing.T) {
	var first, second, roundtrip chatStats
	first.observe(
		M{"timings": M{"prompt_n": 900, "prompt_ms": 1000, "draft_n": 10, "draft_n_accepted": 0, "predicted_n": 10}},
		"llama.cpp",
	)
	second.observe(
		M{
			"timings": M{
				"prompt_per_second": 1500,
				"prompt_ms":         500,
				"draft_n":           30,
				"draft_n_accepted":  15,
				"predicted_n":       12,
			},
		},
		"llama.cpp",
	)
	combined := first.plus(second)
	roundtrip.observe(combined.toolChunk("stop"), "llama.cpp")
	saved := M{}
	roundtrip.save(saved)
	if saved["drafted"] != 40 || saved["accepted"] != 15 || saved["promptMs"] != 1500.0 || saved["promptTps"] != 1100.0 {
		t.Fatal(saved)
	}
	var incomplete chatStats
	incomplete.observe(
		M{"timings": M{"draft_n": 2, "draft_n_accepted": 3, "prompt_ms": 0, "prompt_n": 1, "predicted_n": 12}},
		"llama.cpp",
	)
	if incomplete.drafted != 0 || incomplete.promptRate != 0 || incomplete.plus(first).drafted != 0 ||
		incomplete.plus(first).promptRate != 0 {
		t.Fatal(incomplete)
	}
}
