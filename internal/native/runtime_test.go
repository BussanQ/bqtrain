package native

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCheckpointMetadata(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	s := testService(t)
	dir := join(s.root, "models", "local")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		if err := os.WriteFile(join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.json", `{"model_type":"llama","quantization":{"bits":4,"group_size":64},"max_position_embeddings":8192,"hidden_size":1024,"num_attention_heads":16,"num_key_value_heads":4,"num_hidden_layers":8}`)
	write("tokenizer_config.json", `{"model_max_length":1e30,"chat_template":"tools tool_calls messages"}`)
	write("model.safetensors", "abcd")
	w, ok := s.checkpoint(dir, "")
	meta, _ := w.metadata()
	if !ok || w.format != "mlx" || window(meta) != 8192 || checkMLX(w, meta, M{}) != nil || num(estimate(w, meta, M{"n_ctx": 1024}), "kv_bytes") != 8388608 {
		t.Fatal(w, meta)
	}
	caps := obj(s.describe(w, M{})["capabilities"])
	if caps["tools"] != false || caps["vision"] != false || caps["template_tools"] != true {
		t.Fatal(caps)
	}
	write("model.safetensors.index.json", `{"weight_map":{"layer":"missing.safetensors"}}`)
	if v, _ := s.checkpoint(dir, ""); !v.partial {
		t.Fatal("missing shard accepted")
	}
	write("config.json", `{"vision_config":{"layers":2},"text_config":{"max_position_embeddings":2048}}`)
	w, _ = checkpointWeight(dir, "custom", "", "")
	meta, _ = w.metadata()
	if w.format != "safetensors" || window(meta) != 2048 || meta["vision_config"] != true {
		t.Fatal(w, meta)
	}
	header := `{"__metadata__":{"format":"mlx"}}`
	prefix := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	write("model.safetensors", string(prefix)+header)
	if w, _ = checkpointWeight(dir, "custom", "", ""); w.format != "mlx" || w.nativeMLX("auto") {
		t.Fatal("this text engine should reject vision requests", w)
	}
	write("config.json", `{"model_type":"llama","model_file":"custom.py"}`)
	meta, _ = w.metadata()
	if checkMLX(weight{}, meta, M{}) == nil || w.nativeMLX("auto") {
		t.Fatal("custom model code accepted")
	}
	write("adapter_config.json", "{}")
	if w, _ = checkpointWeight(dir, "custom", "org/MLX", ""); w.format != "adapter" {
		t.Fatal(w)
	}
	if window(nil) != 4096 || templateTools("tools unavailable") {
		t.Fatal("bad fallback")
	}
}

func TestRuntimeBoundaries(t *testing.T) {
	s := testService(t)
	var owner atomic.Bool
	owner.Store(true)
	s.OwnerActive = owner.Load
	rt := func(method string, m M) (M, error) {
		v, e := s.runtimeSettings(httptest.NewRequest(method, "/", nil), m)
		return obj(v), e
	}
	if _, err := rt("POST", M{"action": "enable", "port": float64(0)}); err == nil {
		t.Fatal("missing consent")
	}
	if _, err := rt("PUT", M{"idle_seconds": 1.25}); err == nil {
		t.Fatal("fractional timeout")
	}
	granted, e := rt("POST", M{"action": "enable", "port": float64(0), "authorize": true})
	if e != nil {
		t.Fatal(e)
	}
	base, key := str(granted, "url"), str(granted, "key")
	status, _ := rt("GET", M{})
	if !strings.HasPrefix(base, "http://127.0.0.1:") || key == "" || strings.Contains(encode(status), key) {
		t.Fatal("unexpected API scope")
	}
	check := func(path, body, token, origin string, code int) {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Origin", origin)
		res, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var v M
		if json.NewDecoder(res.Body).Decode(&v) != nil || res.StatusCode != code || code != 200 && str(obj(v["error"]), "type") == "" || strings.Contains(encode(v), key) {
			t.Fatalf("expected %d, got %d", code, res.StatusCode)
		}
	}
	check("/models", "", "", "", 401)
	check("/models", "", "invalid", "", 401)
	check("/models", "", key, "https://untrusted.invalid", 401)
	owner.Store(false)
	check("/models", "", key, "", 401)
	owner.Store(true)
	check("/models", "", key, "", 200)
	check("/models", "{}", key, "", 405)
	check("/../api/chat/threads", "", key, "", 404)
	check("/chat/completions", "{", key, "", 400)
	for _, extra := range []string{`"native_tools":true`, `"mcp_enabled":true`, `"enable_tools":true`, `"provider_id":"remote"`, `"max_tokens":-1`, `"stream":"yes"`, `"chat_template_kwargs":{"test":true}`} {
		check("/chat/completions", `{"model":"x","messages":[{"role":"user","content":"q"}],`+extra+`}`, key, "", 400)
	}
	check("/chat/completions", `{"model":"x","messages":[{"role":"user","content":[{"type":"image_url","image_url":"file:///tmp/data"}]}]}`, key, "", 400)
	check("/chat/completions", `{"model":"x","messages":[{"role":"user","content":"q"}]}`, key, "", 404)
	s.stopAPI()
	granted, e = rt("POST", M{"action": "enable", "port": float64(0), "authorize": true})
	if e != nil {
		t.Fatal(e)
	}
	base = str(granted, "url")
	check("/models", "", key, "", 401)
}

func TestRuntimeLease(t *testing.T) {
	s := testService(t)
	disconnected := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m M
		if json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != "private" || r.Header.Get("Authorization") != "Bearer child" {
			t.Error("unexpected routing")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(disconnected)
		case <-time.After(5 * time.Second):
			t.Error("upstream not cancelled")
		}
	}))
	defer upstream.Close()
	child, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv := &server{file: "/private/path/demo.gguf", id: "demo", key: "child", alias: "private", base: upstream.URL, ctx: 4096, cancel: cancel, done: make(chan struct{})}
	s.mu.Lock()
	s.models = []*server{srv}
	s.idle = time.Minute
	srv.lastUsed = time.Now()
	s.mu.Unlock()
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	req, _ := http.NewRequest("POST", "http://"+s.public.Addr+"/v1/chat/completions", strings.NewReader(`{"model":"`+srv.publicID()+`","stream":true,"messages":[{"role":"user","content":"q"}]}`))
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			s.expireIdle(time.Now().Add(time.Hour))
			if _, err := s.inference(nil, httptest.NewRequest("POST", "/", nil), "inference/unload", M{"model_path": "demo"}); err == nil {
				t.Error("unloaded active request")
			}
		})
	}
	wg.Wait()
	if child.Err() != nil {
		t.Fatal("active process evicted")
	}
	res.Body.Close()
	select {
	case <-disconnected:
	case <-time.After(3 * time.Second):
		t.Fatal("disconnect did not cancel upstream")
	}
	deadline := time.Now().Add(time.Second)
	for s.Busy() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if s.Busy() {
		t.Fatal("stuck lease")
	}
	s.mu.Lock()
	s.active["scheduled-run"] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	s.expireIdle(time.Now().Add(time.Hour))
	if child.Err() != nil {
		t.Fatal("running task evicted")
	}
	s.releaseGeneration("scheduled-run")
	s.expireIdle(time.Now())
	if child.Err() != nil {
		t.Fatal("did not renew idle timer")
	}
	s.expireIdle(time.Now().Add(time.Hour))
	if child.Err() == nil {
		t.Fatal("idle process retained")
	}
}

func TestMLXLifecycle(t *testing.T) {
	path := os.Getenv("BQ_NATIVE_MLX")
	if path == "" {
		t.Skip("requires local synthetic MLX")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	s := testService(t)
	v, ok := s.checkpoint(path, "")
	if !ok {
		t.Fatal("fixture missing")
	}
	run := func(id string) error {
		_, e := s.loadNative(httptest.NewRequest("POST", "/", nil), path, "", M{"load_request_id": id}, &v)
		return e
	}
	result := make(chan error, 1)
	go func() { result <- run("first") }()
	deadline := time.Now().Add(time.Second)
	for !s.Busy() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if e := run("concurrent"); e == nil || !strings.Contains(e.Error(), "正在加载") {
		t.Fatal(e)
	}
	cancel := func(id string) error {
		_, e := s.inference(nil, httptest.NewRequest("POST", "/", nil), "inference/unload", M{"model_path": path, "cancel_load_request_id": id})
		return e
	}
	if cancel("stale") == nil || cancel("first") != nil || <-result == nil {
		t.Fatal("loading cancellation failed")
	}
	if e := run("next"); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	srv := s.models[0]
	s.mu.Unlock()
	ctx, cancelChat := context.WithCancel(t.Context())
	reply, err := s.complete(ctx, srv, M{"stream": true, "messages": []M{{"role": "user", "content": "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 1)
	_, err = io.ReadFull(reply.Body, b)
	cancelChat()
	reply.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	proc, e := os.FindProcess(srv.pid)
	if e != nil || proc.Kill() != nil {
		t.Fatal("failed to inject worker crash")
	}
	select {
	case <-srv.done:
	case <-time.After(5 * time.Second):
		t.Fatal("not reaped")
	}
	if n, _ := s.ModelState(); n != 0 {
		t.Fatal("stale resident")
	}
	if e := run("reloaded"); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	srv = s.models[0]
	s.mu.Unlock()
	s.cancel()
	select {
	case <-srv.done:
	case <-time.After(5 * time.Second):
		t.Fatal("parent cancellation did not reap worker")
	}
}
