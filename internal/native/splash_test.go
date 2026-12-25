package native

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSplashPreflight(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := testService(t)
	rt := func(method string, m M) (M, error) {
		out, err := s.runtimeSettings(httptest.NewRequest(method, "/", nil), m)
		return obj(out), err
	}
	if _, err := rt("PUT", M{"splash": "relative/splash", "idle_seconds": float64(0)}); err == nil {
		t.Fatal("relative launcher accepted")
	}
	path := join(t.TempDir(), "splash")
	if _, err := rt("PUT", M{"splash": path, "idle_seconds": float64(0)}); err != nil {
		t.Fatal(err)
	}
	if got, err := rt("PUT", M{"idle_seconds": float64(1)}); err != nil || got["splash"] != path || got["splash_reason"] == nil {
		t.Fatal(got, err)
	}
	if _, err := rt("POST", M{"action": "probe_splash"}); err == nil {
		t.Fatal("missing dependency")
	}
	req := httptest.NewRequest("POST", "/", nil)
	if _, err := s.inference(nil, req, "inference/load", M{"engine": "splash", "model_path": "org/missing"}, nil); err == nil || err == pass || req.Header.Get("X-BQ-Studio") != "" {
		t.Fatal("unavailable model delegated", err)
	}

	draft := t.TempDir()
	for file, content := range map[string]string{"config.json": `{"architectures":["DFlash2DraftModel"],"hidden_size":5120,"num_target_layers":64,"vocab_size":248320}`, "model.safetensors": "synthetic"} {
		if err := os.WriteFile(join(draft, file), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	w := weight{path: join(t.TempDir(), "test.gguf"), size: 1, format: "gguf"}
	meta := M{"general.architecture": "qwen35", "embedding_length": 5120, "block_count": 65, "nextn_predict_layers": 1}
	if _, err := checkSplash(w, meta, M{"splash_draft": draft}); err != nil {
		t.Fatal(err)
	}
	for _, m := range []M{{}, {"trust_remote_code": true}, {"is_lora": true}, {"llama_extra_args": []any{"--host", "0.0.0.0"}}, {"splash_memory_gib": 1.5}, {"max_seq_length": 1048577}} {
		if len(m) > 0 {
			m["splash_draft"] = draft
		}
		if _, err := checkSplash(w, meta, m); err == nil {
			t.Fatal("unsafe options", m)
		}
	}
	meta["general.architecture"] = "llama"
	if _, err := checkSplash(w, meta, M{"splash_draft": draft}); err == nil {
		t.Fatal("unsupported GGUF accepted")
	}
	dir := t.TempDir()
	if err := s.set(overrides, M{dir: M{"engine": "splash", "splash_draft": draft}}); err != nil {
		t.Fatal(err)
	}
	if why := s.taskStudioReason(s.db, M{"model": dir}); why != "" {
		t.Fatal(why)
	}
	if srv := (&server{engine: "splash", format: "mlx"}).row(); srv["is_gguf"] != false {
		t.Fatal(srv)
	}
}

func TestSplashProtocol(t *testing.T) {
	srv := &server{alias: "local/random", key: "private", engine: "splash"}
	if _, e := srv.splashPayload(M{"messages": []any{M{"content": []any{M{"type": "image_url"}}}}}); e == nil {
		t.Fatal("image input accepted")
	}
	payload, e := srv.splashPayload(M{"encrypted_api_key": "secret", "provider_id": "id", "model": "path", "repetition_penalty": 1.2, "enable_thinking": false, "thread_id": "thread"})
	if e != nil || len(payload) != 3 || payload["model"] != srv.alias || payload["enable_thinking"] != false || payload["repetition_penalty"] != 1.2 {
		t.Fatal(payload, e)
	}
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" {
			t.Error("missing private auth")
		}
		switch r.URL.Path {
		case "/ready":
			fmt.Fprint(w, `{"status":"ok"}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"local/random","context_length":7890,"vision":false}]}`)
		case "/status":
			fmt.Fprint(w, `{"memory_plan":{"budget":{"hard_budget_bytes":1234}}}`)
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer fake.Close()
	srv.base = fake.URL
	if !srv.splashReady(t.Context()) || srv.ctx != 7890 || srv.estimated != 1234 {
		t.Fatal("incorrect readiness")
	}
	srv.alias = "local/rand"
	if srv.splashReady(t.Context()) {
		t.Fatal("wrong process accepted")
	}
	var stats chatStats
	stats.observe(M{"timings": M{"prompt_n": 80, "cache_n": 70, "predicted_n": 8, "predicted_ms": 100, "predicted_per_second": 40}}, "splash")
	if stats.rate != 40 || stats.input != 80 || stats.tokens != 8 {
		t.Fatal(stats)
	}
}

func TestSplashLaunchIsolation(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("requires Unix process group on Mac")
	}
	s := testService(t)
	t.Setenv("HF_TOKEN", "never-inherit")
	t.Setenv("SPLASH_API_KEY", "never-inherit")
	srv := &server{engine: "splash", key: randomID(), done: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd, cleanup, err := srv.splashProcess(ctx, "/trusted/splash", []string{"serve"})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if strings.Contains(strings.Join(cmd.Args, " "), srv.key) || strings.Contains(strings.Join(cmd.Env, " "), "never-inherit") || !strings.HasPrefix(cmd.Args[len(cmd.Args)-1], "unix:/") {
		t.Fatal("worker isolation")
	}
	if st, e := os.Stat(cmd.Dir); e != nil || st.Mode().Perm() != 0700 {
		t.Fatal("socket directory permissions")
	}
	path := filepath.Join(t.TempDir(), "splash")
	if err = os.WriteFile(path, []byte("#!/bin/sh\necho \"failed $SPLASH_API_KEY\" >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	err = s.spawn(ctx, path, srv, []string{"serve"})
	if err == nil || strings.Contains(err.Error(), srv.key) || len(s.models) > 0 {
		t.Fatal("failed startup leaked state")
	}
}
