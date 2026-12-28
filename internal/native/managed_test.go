package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/engines"
)

func TestManagedEngineBoundary(t *testing.T) {
	s := testService(t)
	h := &s.managed
	id := engines.Strata
	r := httptest.NewRequest("POST", "/", nil)
	action := M{"engine": id, "action": "remove", "confirmed": true, "version": s.engineStore().Status(id).Version}
	if _, e := s.managedHTTP(WithClientLocation(r, false, true), action); e != noAccess {
		t.Fatal("remote install", e)
	}
	action["version"] = "different"
	if _, e := s.managedHTTP(r, action); e == nil {
		t.Fatal("stale")
	}
	release, e := h.lease(id)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.runManaged(id, "repair", nil); !errors.Is(e, busyEngine) {
		t.Fatal(e)
	}
	release()
	release()
	started := make(chan struct{})
	v, e := s.runManaged(id, "install", func(ctx context.Context, log engines.Progress) error {
		log("download", 1, 3, "some api_key=secret api")
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	if e != nil {
		t.Fatal(e)
	}
	<-started
	if _, e = h.lease(id); !errors.Is(e, busyEngine) {
		t.Fatal(e)
	}
	if _, e = s.runManaged(engines.FastFlow, "update", nil); !errors.Is(e, busyEngine) {
		t.Fatal(e)
	}
	if _, e = s.managedHTTP(r, M{"action": "cancel", "id": "x"}); e == nil {
		t.Fatal("wrong job")
	}
	for _, local := range []bool{true, false} {
		snapshot := s.managedStatus(local)
		log := snapshot["job"].(managedJob)
		if strings.Contains(encode(log), "secret") || local != (len(log.Log) > 0) {
			t.Fatal(log)
		}
	}
	if _, e = s.managedHTTP(r, M{"action": "cancel", "id": v.(managedJob).ID}); e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		if s.managedStatus(true)["job"].(managedJob).State == "cancelled" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("still running")
		}
		time.Sleep(time.Millisecond * 5)
	}
	release, e = h.lease(id)
	if e != nil {
		t.Fatal(e)
	}
	release()
}

func TestManagedEngineRunner(t *testing.T) {
	if i := slices.Index(os.Args, "--"); i < 0 || !slices.Contains(os.Args, "--served-model-name") {
		t.Skip("child")
	}
	flag := func(k string) string {
		if i := slices.Index(os.Args, k); i > 0 && i+1 < len(os.Args) {
			return os.Args[i+1]
		}
		return ""
	}
	key := os.Getenv("VLLM_API_KEY")
	if key == "" {
		key = flag("--api-key")
	}
	if flag("--host") != "127.0.0.1" || key == "" || os.Getenv("CUDA_VISIBLE_DEVICES") != "GPU-b,GPU-a" ||
		os.Getenv("HF_TOKEN") != "" {
		t.Fatal("incorrect process isolation")
	}
	alias := flag("--served-model-name")
	listener, e := net.Listen("tcp4", "127.0.0.1:"+flag("--port"))
	if e != nil {
		t.Fatal(e)
	}
	e = http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			if flag("--seed") == "911" {
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, encode(M{"data": []M{{"id": alias, "max_model_len": 1024}}}))
		case "/v1/chat/completions":
			var m M
			if json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != alias || m["thread_id"] != nil ||
				m["chat_template"] != nil ||
				m["repetition_penalty"] != 1.1 {
				w.WriteHeader(400)
				return
			}
			fmt.Fprint(
				w,
				`{"choices":[{"message":{"role":"assistant","content":"local fixture"},"finish_reason":"stop"}]}`,
			)
		case "/tokenize":
			fmt.Fprint(w, `{"count":8}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Fatal(e)
}

func TestManagedEngineSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX launcher")
	}
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	script := join(dir, "fake python")
	if e = os.WriteFile(script, []byte("#!/bin/sh\nexec '"+strings.ReplaceAll(exe, "'", "'\\''")+"' -test.run='^TestManagedEngineRunner$' -- \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("BQTRAIN_VLLM_PYTHON", script)
	t.Setenv("BQTRAIN_SGLANG_PYTHON", script)
	t.Setenv("HF_TOKEN", "must-not-propagate")
	s := testService(t)
	s.cfg.Tools = true
	s.managed.store.Platform = engines.Platform{OS: "linux", Arch: "amd64", Device: "cuda"}
	s.training.device = "cuda"
	s.training.gpuSelectors = []string{"GPU-a", "GPU-b"}
	s.training.cards = []M{{"total_gb": 24.0, "free_gb": 22.0}, {"total_gb": 16.0, "free_gb": 8.5}}
	path := join(dir, "demo")
	os.MkdirAll(path, 0700)
	for name, v := range map[string]string{"config.json": `{"model_type":"qwen3","num_attention_heads":8,"num_key_value_heads":2,"num_hidden_layers":8,"hidden_size":64,"max_position_embeddings":2048,"vision_config":{"test":true}}`, "tokenizer_config.json": `{"chat_template":"{{ messages }} tools tool_call"}`, "tokenizer.json": `{"model":{"type":"BPE","vocab":{"a":0}}}`, "model.safetensors": "tinyfixture"} {
		if e = os.WriteFile(join(path, name), []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, id := range []string{engines.VLLM, engines.SGLang} {
		opts := M{
			"engine":                id,
			"model_path":            path,
			"gpu_ids":               []any{1., 0.},
			"max_seq_length":        1024,
			"engine_precision":      "bf16",
			"engine_kv_cache_dtype": "fp8",
			"engine_parallelism":    "tensor",
		}
		check := agentAPI(t, s, "POST", "inference/validate", opts, 200)
		if check["fraction"] != .5 || check["is_vision"] != true || str(check, "tool_parser") == "" {
			t.Fatal(check)
		}
		row := agentAPI(t, s, "POST", "inference/load", opts, 200)
		if row["engine"] != id || num(row, "pid") < 1 || obj(row["capabilities"])["tools"] != true {
			t.Fatal(row)
		}
		if _, e = s.runManaged(id, "remove", nil); e != busyEngine {
			t.Fatal("lease", e)
		}
		input := M{
			"model":              path,
			"thread_id":          "private",
			"chat_template":      "must-not-forward",
			"repetition_penalty": 1.1,
			"messages":           []any{M{"role": "user", "content": "hello"}},
		}
		if n := agentAPI(t, s, "POST", "inference/chat/count_tokens", input, 200); num(n, "input_tokens") != 8 {
			t.Fatal(n)
		}
		if answer := agentAPI(t, s, "POST", "inference/chat/completions", input, 200); !strings.Contains(
			encode(answer),
			"local fixture",
		) {
			t.Fatal(answer)
		}
		invalid := maps.Clone(opts)
		invalid["gpu_ids"] = []any{3.}
		invalid["force_reload"] = true
		agentAPI(t, s, "POST", "inference/load", invalid, 400)
		if n, _ := s.ModelState(); n != 1 {
			t.Fatal("evicted before checking")
		}
		agentAPI(t, s, "POST", "inference/unload", M{"model_path": path, "expected_pid": row["pid"]}, 200)
		if n, _ := s.ModelState(); n != 0 {
			t.Fatal("not unloaded")
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 900*time.Millisecond)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, "POST", "/", nil)
	_, e = s.inference(
		nil,
		req,
		"inference/load",
		M{"engine": "vllm", "model_path": path, "engine_seed": 911, "gpu_ids": []any{1., 0.}},
	)
	if e == nil || ctx.Err() == nil {
		t.Fatal("did not cancel", e)
	}
	if n, _ := s.ModelState(); n != 0 || len(s.managedStatus(true)["in_use"].([]string)) != 0 {
		t.Fatal("stale runtime")
	}
}

func TestManagedEngineCatalog(t *testing.T) {
	dir := t.TempDir()
	settings := M{
		"name":                   "Qwen3-VL-4B-NPU2",
		"url":                    "https://huggingface.co/FastFlowLM/Qwen3-VL-4B-NPU2",
		"files":                  []string{"model.q4nx"},
		"default_context_length": 8192,
		"max_prefill_len":        2048,
		"size":                   int64(3100000000),
		"label":                  []string{"vision", "tool-calling"},
	}
	body := M{"models": M{"qwen3vl": M{"4b": settings, "--host": settings}, "--context": M{"4b": settings}}}
	if e := os.WriteFile(join(dir, "model_list.json"), []byte(encode(body)), 0600); e != nil {
		t.Fatal(e)
	}
	rt := engines.Runtime{ID: engines.FastFlow, Directory: dir}
	rows := npuCatalog(rt, dir)
	if len(rows) != 1 || rows[0].Tag != "qwen3vl:4b" || rows[0].Size != 3100000000 {
		t.Fatal(rows)
	}
	p := &managedPlan{runtime: rt, data: dir}
	v := weight{path: rows[0].ID}
	args := M{"npu_power_mode": "balanced", "npu_prefill_chunk_len": 1024., "npu_img_pre_resize": 2.}
	if e := p.setupNPU(v, args); e != nil {
		t.Fatal(e)
	}
	if !p.vision || p.toolParser == "" ||
		strings.Join(p.args, " ") != "--pmode balanced --prefill-chunk-len 1024 --img-pre-resize 2" {
		t.Fatal(p)
	}
	args["npu_prefill_chunk_len"] = 2049.
	if e := p.setupNPU(v, args); e == nil {
		t.Fatal("too long")
	}
	if e := p.setupNPU(weight{path: "npu:flm:--version"}, M{}); e == nil {
		t.Fatal("unknown model")
	}
	for _, id := range []string{engines.Strata, engines.ExLlama, engines.Lemonade, engines.FastFlow} {
		p := &managedPlan{
			runtime: engines.Runtime{
				ID:         id,
				Executable: join(dir, "server"),
				Script:     join(dir, "cli.py"),
				Directory:  dir,
			},
			data:  dir,
			model: join(dir, "folder with spaces"),
			tag:   "sample",
		}
		srv := &server{key: randomID(), ctx: 8192, engine: id}
		cmd, clean, e := p.command(t.Context(), srv, 3499)
		if e != nil {
			t.Fatal(e)
		}
		if id == engines.ExLlama {
			cfg := configAt(join(cmd.Dir, "config.yml"))
			auth := configAt(join(cmd.Dir, "api_tokens.yml"))
			if str(auth, "api_key") != srv.key || obj(cfg["network"])["host"] != "127.0.0.1" ||
				num(obj(cfg["network"]), "port") != 3499 {
				t.Fatal("tabby config")
			}
		} else if !slices.Contains(cmd.Args, "3499") || id != engines.Strata && !slices.Contains(cmd.Args, "127.0.0.1") {
			t.Fatal("unsafe binding", id)
		}
		clean()
	}
}
func TestManagedEngineOfficialNPU(t *testing.T) {
	root := os.Getenv("BQTRAIN_ENGINE_FIXTURES")
	if root == "" {
		t.Skip("requires FastFlowLM and Lemonade registry files from release archives")
	}
	sample := t.TempDir()
	os.Mkdir(join(sample, "resources"), 0700)
	for _, tc := range []struct{ id, src, dst string }{{engines.FastFlow, "flm-models.json", "model_list.json"}, {engines.Lemonade, "lemon-models.json", "resources/server_models.json"}} {
		input, e := os.ReadFile(join(root, tc.src))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(join(sample, tc.dst), input, 0600); e != nil {
			t.Fatal(e)
		}
		rt := engines.Runtime{ID: tc.id, Directory: sample}
		rows := npuCatalog(rt, t.TempDir())
		if len(rows) < 2 {
			t.Fatal("missing models", tc.id)
		}
		for _, entry := range rows {
			p := managedPlan{runtime: rt, data: sample}
			if e = p.setupNPU(weight{path: entry.ID}, M{}); e != nil || entry.Size < 1 || p.tag != entry.Tag {
				t.Fatal(entry, e)
			}
		}
		t.Log(tc.id, len(rows), "chat models")
	}
}
func TestManagedEngineModelPin(t *testing.T) {
	model := t.TempDir()
	for name, content := range map[string]string{"config.json": `{"auto_map":{"AutoModel":"example.Test"}}`, "example.py": "class Test: pass", "weights.safetensors": "fixture"} {
		if e := os.WriteFile(join(model, name), []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	s := testService(t)
	report, e := s.inspectModelCode(httptest.NewRequest("POST", "/", nil), model)
	if e != nil {
		t.Fatal(e)
	}
	a := M{"fingerprint": report["fingerprint"], "confirm": true}
	if _, e = s.authorizeCode(httptest.NewRequest("POST", "/", nil), a); e != nil {
		t.Fatal(e)
	}
	m := M{"trust_remote_code": true, "approved_remote_code_fingerprint": a["fingerprint"]}
	if e = s.checkCode(m, model); e != nil {
		t.Fatal(e)
	}
	p := managedPlan{data: t.TempDir(), model: model, trusted: m["_code_review"].(*codeReview)}
	out, cleanup, e := p.pinModel(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	defer cleanup()
	if e = os.WriteFile(join(model, "example.py"), []byte("replacement"), 0600); e != nil {
		t.Fatal(e)
	}
	if string(smallFile(join(out, "example.py"))) != "class Test: pass" {
		t.Fatal("live script")
	}
	if _, _, e = p.pinModel(t.Context()); !errors.Is(e, errReview) {
		t.Fatal("changed script", e)
	}
}
