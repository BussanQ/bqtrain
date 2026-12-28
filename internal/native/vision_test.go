package native

import (
	"bytes"
	"encoding/base64"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestLocalVisionInference(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("optional offline vision generation")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	t.Setenv("HF_HUB_OFFLINE", "1")
	t.Setenv("BQTRAIN_MLX_PYTHON", py)
	prepare := func(script, path string) {
		cmd := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", script+".py"), path)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(e, string(b))
		}
	}
	prepare("tiny_modalities", root)
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(s string) { t.Log(s) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	b, e := os.ReadFile(join(root, "vision", "color.png"))
	if e != nil {
		t.Fatal(e)
	}
	img := "data:image/png;base64," + base64.StdEncoding.EncodeToString(b)
	for _, id := range []string{"transformers", "mlx-vlm"} {
		t.Run(id, func(t *testing.T) {
			path := join(root, "vision")
			if id == "mlx-vlm" {
				if os.Getenv("BQTRAIN_MLX_TEST") != "1" || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
					t.Skip("MLX on Apple Silicon")
				}
				prepare("tiny_vision", path)
				path += "-mlx"
			}
			opts := M{"engine": "auto", "model_path": path, "max_seq_length": 256}
			plan := agentAPI(t, s, "POST", "inference/engine-route", opts, 200)
			if plan["engine"] != id {
				t.Fatal(plan)
			}
			checked := agentAPI(t, s, "POST", "inference/validate", opts, 200)
			if checked["is_vision"] != true || checked["warning"] != nil {
				t.Fatal(checked)
			}
			row := agentAPI(t, s, "POST", "inference/load", opts, 200)
			if obj(row["capabilities"])["vision"] != true || row["engine"] != id {
				t.Fatal(row)
			}
			defer agentAPI(t, s, "POST", "inference/unload", M{"model_path": path}, 200)
			m := M{"model": path, "temperature": 0.0, "max_tokens": 3}
			query := M{"role": "user", "content": "blue?"}
			m["messages"] = []any{query}
			plain := agentAPI(t, s, "POST", "inference/chat/count_tokens", m, 200)
			image := M{"type": "image_url", "image_url": M{"url": img}}
			query["content"] = []any{image, M{"type": "text", "text": "blue?"}}
			count := agentAPI(t, s, "POST", "inference/chat/count_tokens", m, 200)
			n := num(count, "input_tokens")
			if n <= num(plain, "input_tokens") {
				t.Fatal(count, plain)
			}
			reply := agentAPI(t, s, "POST", "inference/chat/completions", m, 200)
			usage := obj(reply["usage"])
			if num(usage, "prompt_tokens") != n || num(usage, "completion_tokens") < 1 {
				t.Fatal(reply)
			}
			m["stream"] = true
			req := httptest.NewRequest("POST", "/api/inference/chat/completions", strings.NewReader(encode(m)))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			if !s.Handle(w, req) || w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("[DONE]")) ||
				strings.Contains(w.Body.String(), "base64,") {
				t.Fatal(w.Code, w.Body.String())
			}
			t.Logf(
				"text %d, with image %d, generated %d tokens",
				num(plain, "input_tokens"),
				n,
				num(usage, "completion_tokens"),
			)
			s.mu.Lock()
			m["model"] = s.resident(path).publicID()
			s.mu.Unlock()
			m["stream"] = false
			publicReq := httptest.NewRequest("POST", "/v1/chat/completions", strings.NewReader(encode(m)))
			w = httptest.NewRecorder()
			s.serveAPI(w, publicReq, apiGrant{key: []string{str(m, "model")}})
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"completion_tokens"`) ||
				strings.Contains(w.Body.String(), "base64,") {
				t.Fatal("public", w.Code, w.Body.String())
			}
			m["model"] = path
			image["image_url"] = M{"url": "file:///outside.png"}
			agentAPI(t, s, "POST", "inference/chat/count_tokens", m, 400)
		})
	}
}
