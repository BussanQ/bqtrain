//go:build darwin && arm64

package main

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// A disposable executable that supports both probe contracts and the
// loopback health/model endpoints. No third-party package or weights.
const engineStub = `#!/usr/bin/python3 -I
import sys, json, os
from http.server import BaseHTTPRequestHandler, HTTPServer
args = sys.argv[1:]
if "--version" in args:
    print("version: 9012")
    sys.exit()
if len(args) == 3:
    print("mlx mlx_lm numpy coremltools" if "find_spec" in args[-1] else "0.42.0")
    sys.exit()
if args[-1] in ("mlx-lm","transformers"):
    args=args[:-1]
alias = args[args.index("--alias")+1] if "--alias" in args else args[-3]
class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"data":[{"id":alias}]}).encode())
    def do_POST(self):
        body=json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(200)
        if body.get("tools"):
            self.send_header("Content-Type","application/json")
            self.end_headers()
            last=body["messages"][-1]
            if last["role"]=="tool":
                message={"role":"assistant","content":"confirmed-fixture" if "拒绝" not in last.get("content","") else "declined-fixture"}
            else:
                message={"role":"assistant","tool_calls":[{"id":"files","type":"function","function":{"name":"list_files","arguments":json.dumps({"path":"."})}}]}
            self.wfile.write(json.dumps({"choices":[{"message":message,"finish_reason":"tool_calls" if "tool_calls" in message else "stop"}]}).encode())
            return
        if body.get("stream"):
            self.send_header("Content-Type","text/event-stream")
            self.end_headers()
            self.wfile.write(b'data: {"choices":[{"delta":{"content":"fixture reply"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n')
            return
        self.end_headers()
        self.wfile.write(b'{"choices":[{"message":{"role":"assistant","content":"fixture reply"}}]}')
HTTPServer(("127.0.0.1", int(args[-1])), Handler).serve_forever()
`

func engineFixture(t *testing.T) (*App, string, string, string) {
	t.Helper()
	return isolatedEngines(t, false)
}
func isolatedEngines(t *testing.T, toolsEnabled bool) (*App, string, string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	t.Setenv("BQTRAIN_MLX_PYTHON", "")
	t.Setenv("BQTRAIN_PYTHON", "")
	t.Setenv("OLLAMA_MODELS", t.TempDir())
	// Node and a real llama-server may share a Homebrew bin directory.
	tools := t.TempDir()
	if node, err := exec.LookPath("node"); err == nil {
		if err := os.Symlink(node, filepath.Join(tools, "node")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+":/usr/bin:/bin:/usr/sbin:/sbin")
	root := t.TempDir()
	bin := t.TempDir()
	t.Setenv("BQ_ENGINE_BIN", bin)
	gguf := filepath.Join(root, "models", "Demo.gguf")
	text := filepath.Join(root, "models", "Demo-Text")
	for _, dir := range []string{bin, text} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	header := `{"model.layers.0.self_attn.q_proj.weight":{"dtype":"F16","shape":[1,64],"data_offsets":[0,128]}}`
	weights := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	for path, b := range map[string]string{
		filepath.Join(bin, "llama-server"):           engineStub,
		filepath.Join(bin, "python"):                 engineStub,
		filepath.Join(bin, "splash"):                 "#!/bin/sh\necho Splash 1.8.0\n",
		filepath.Join(text, "config.json"):           `{"model_type":"llama","max_position_embeddings":1024}`,
		filepath.Join(text, "tokenizer_config.json"): `{"chat_template":"{{messages}}"}`,
		filepath.Join(text, "model.safetensors"):     string(weights) + header + string(make([]byte, 128)),
		gguf:                                         string(binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint64(binary.LittleEndian.AppendUint32([]byte("GGUF"), 3), 1), 0)),
	} {
		if err := os.WriteFile(path, []byte(b), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := hostenv.Config{Tools: toolsEnabled}
	if toolsEnabled {
		cfg.LlamaDir = bin
	}
	a := localApp(t, root, cfg)
	call(t, a, "/api/settings/native-runtime", "PUT", data{"idle_seconds": 90, "splash": ""})
	return a, bin, text, gguf
}

func TestTurnPermissionBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Chromium and built UI")
	}
	t.Setenv("BQTRAIN_HOST_TOOLS", "")
	a, bin, _, file := isolatedEngines(t, true)
	if a.State().Config.LlamaDir != bin {
		t.Fatal("stub not selected")
	}
	approvals := make(chan string, 3)
	a.local.bench.ConfirmTurn = func(mode string) bool { approvals <- mode; return mode == "automatic" }
	call(
		t,
		a,
		"/api/inference/load",
		"POST",
		data{
			"model_path":             file,
			"engine":                 "llama.cpp",
			"max_seq_length":         4096,
			"chat_template_override": "{{tools}} {{tool_call}} {{messages}}",
		},
	)
	browserFixture(t, a, "turn-access")
	if len(approvals) != 1 || <-approvals != "automatic" {
		t.Fatal("unexpected confirmation count")
	}
}

func TestEngineManagerBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Chromium and built UI")
	}
	a, _, _, _ := engineFixture(t)
	browserFixture(t, a, "engines")
	if a.State().PID != 0 {
		t.Fatal("unexpected training worker")
	}
}

func TestEngineRoutes(t *testing.T) {
	a, bin, text, file := engineFixture(t)
	const pref = "/api/settings/default-engine"
	const path = "/api/settings/llama-cpp-path"
	const override = "/api/settings/openai-auto-switch/overrides"
	check := func(url, method string, body data, key string, want any) {
		t.Helper()
		v := parse(t, call(t, a, url, method, body))
		if v[key] != want {
			t.Fatalf("%s want %v got %v", url, want, v)
		}
	}
	check(pref, "GET", nil, "engine", "auto")
	check(pref, "PUT", data{"engine": "mlx-lm"}, "engine", "mlx-lm")
	check(path, "PUT", data{"path": bin}, "directory", bin)
	if a.State().Config.LlamaDir != bin {
		t.Fatal("desktop path not synchronized")
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	cfg, err := hostenv.Load(a.State().Home)
	if err != nil || cfg.LlamaDir != bin {
		t.Fatal(cfg, err)
	}
	a = localApp(t, a.State().Home, cfg)
	check(pref, "GET", nil, "engine", "mlx-lm")
	check("/api/llama/update-status?local_only=true", "GET", nil, "installed_tag", "b9012")
	check(
		"/api/settings/native-runtime",
		"PATCH",
		data{"python": filepath.Join(bin, "python")},
		"idle_seconds",
		float64(90),
	)
	check("/api/settings/native-runtime", "GET", nil, "splash_source", "已禁用")
	for _, tc := range []struct{ model, explicit, saved, want string }{
		{text, "", "", "mlx-lm"}, {file, "", "", "llama.cpp"}, {file, "", "llama_cpp", "llama.cpp"}, {file, "llama.cpp", "splash", "llama.cpp"}, {text, "mlx-lm", "llama.cpp", "mlx-lm"},
	} {
		call(t, a, override, "PUT", data{"model_id": tc.model, "engine": tc.saved})
		body := data{"model_path": tc.model, "use_saved_settings": true}
		if tc.explicit != "" {
			body["engine"] = tc.explicit
		}
		for _, op := range []string{"engine-route", "validate", "load"} {
			check("/api/inference/"+op, "POST", body, "engine", tc.want)
		}
		check(pref, "PUT", data{"engine": "splash"}, "engine", "splash")
		check("/api/inference/status", "GET", nil, "engine", tc.want)
		call(t, a, "/api/inference/unload", "POST", body)
		call(t, a, pref, "PUT", data{"engine": "mlx-lm"})
	}
	call(t, a, override, "PUT", data{"model_id": text, "engine": "auto"})
	call(
		t,
		a,
		"/api/chat/threads",
		"POST",
		data{"id": "engine-test", "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8}},
	)
	task := taskPost(
		t,
		a,
		"",
		data{
			"title":           "MLX",
			"prompt":          "fixture",
			"reasoningEffort": "off",
			"timezone":        "UTC",
			"schedule":        data{"kind": "hourly", "hours": 1},
			"threadId":        "engine-test",
			"model":           text,
			"allowModelLoad":  true,
			"notify":          "none",
		},
		201,
	)
	id := task["id"].(string)
	taskPost(t, a, "/"+id+"/run", data{"loadModel": true}, 202)
	deadline := time.Now().Add(6 * time.Second)
	for a.State().ModelCount == 0 && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	check("/api/inference/status", "GET", nil, "engine", "mlx-lm")
	awaitTask(t, a, id)
	for _, op := range []string{"validate", "estimate-memory", "load"} {
		code, msg := requestLocal(
			a.State().Base,
			"/api/inference/"+op,
			"POST",
			data{"engine": "llama.cpp", "model_path": text},
			false,
		)
		if code == 200 || !strings.Contains(msg, "GGUF") {
			t.Fatal(op, code, msg)
		}
	}
	if a.State().PID != 0 {
		t.Fatal("unexpected training worker")
	}
	check(path, "PUT", data{"path": ""}, "path", "")
}

func TestEngineOwnerIsolation(t *testing.T) {
	a, bin, _, _ := engineFixture(t)
	base := a.State().Base
	path := "/api/settings/llama-cpp-path"
	call(t, a, path, "PUT", data{"path": bin})
	if code, msg := requestLocal(base, "/api/llama/update", "POST", data{}, false); code != 400 ||
		!strings.Contains(msg, "指定目录不会被覆盖") {
		t.Fatal(code, msg)
	}
	if code, _ := requestLocal(base, path, "PUT", data{"path": t.TempDir()}, false); code != 400 ||
		a.State().Config.LlamaDir != bin {
		t.Fatal("invalid path accepted")
	}
	// A stopped gateway must not expose the native manager or change settings.
	a.mu.Lock()
	a.state.Phase = "stopped"
	a.mu.Unlock()
	for _, p := range []string{path, "/api/settings/default-engine", "/api/settings/native-runtime", "/api/inference/engine-route", "/api/llama/backend"} {
		for _, method := range []string{"GET", "PUT", "POST"} {
			if code, _ := requestLocal(base, p, method, data{"path": "", "engine": "splash", "backend": "cpu"}, false); code != 401 {
				t.Fatal(method, p, code)
			}
		}
	}
	a.mu.Lock()
	a.state.Phase = "running"
	a.mu.Unlock()
	if a.State().Config.LlamaDir != bin ||
		parse(t, call(t, a, "/api/settings/default-engine", "GET", nil))["engine"] != "auto" {
		t.Fatal("unauthorized write")
	}
}
