//go:build darwin && arm64

package main

import (
	"bufio"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// Opt-in, synthetic local fixtures only. No hosted provider or online requests.
func TestNativeDualEngine(t *testing.T) {
	dir, file, mlx := os.Getenv("BQ_NATIVE_ENGINE"), os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_MLX")
	if dir == "" || file == "" || mlx == "" {
		t.Skip("requires local synthetic fixtures")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	a := localApp(t, t.TempDir(), hostenv.Config{LlamaDir: dir})
	const runtime = "/api/settings/native-runtime"
	call(t, a, runtime, "PUT", data{"python": os.Getenv("BQTRAIN_MLX_PYTHON"), "idle_seconds": 0})
	call(t, a, "/api/hub/scan-folders", "POST", data{"path": mlx})
	if rows := call(t, a, "/api/inference/models", "GET", nil); !strings.Contains(rows, `"engine":"mlx-lm"`) {
		t.Fatal(rows)
	}
	load := data{"model_path": mlx, "max_seq_length": 512}
	if q := parse(t, call(t, a, "/api/inference/estimate-memory", "POST", load)); q["n_ctx"] != float64(512) || q["kv_estimable"] != true {
		t.Fatal(q)
	}
	call(t, a, "/api/inference/load", "POST", load)
	req := data{"model": mlx, "messages": []data{{"role": "user", "content": "apple"}}, "max_tokens": 8, "temperature": 0, "stream": true}
	call(t, a, "/api/inference/chat/count_tokens", "POST", req)
	if raw := call(t, a, "/api/inference/chat/completions", "POST", req); !strings.Contains(raw, "[DONE]") || !strings.Contains(raw, "completion_tokens") {
		t.Fatal(raw)
	}
	call(t, a, "/api/inference/load", "POST", data{"model_path": file, "alongside": true, "max_seq_length": 512})
	cfg := parse(t, call(t, a, runtime, "POST", data{"action": "enable", "authorize": true, "port": 0}))
	if a.State().PID != 0 || len(cfg["models"].([]any)) != 2 {
		t.Fatal("expected both engines without a training process")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	endpoint := cfg["url"].(string)
	request := func(path, body string) *http.Response {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r, _ := http.NewRequest(method, endpoint+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+cfg["key"].(string))
		r.Header.Set("Content-Type", "application/json")
		res, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := request("/models", "")
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if strings.Contains(string(raw), file) || strings.Contains(string(raw), mlx) {
		t.Fatal("path leaked")
	}
	rows := parse(t, string(raw))["data"].([]any)
	if len(rows) != 2 {
		t.Fatal(string(raw))
	}
	for _, row := range rows {
		id := row.(data)["id"].(string)
		if row.(data)["context_length"] != float64(512) {
			t.Fatal(row)
		}
		body := `{"model":"` + id + `","messages":[{"role":"user","content":"apple"}],"temperature":0,"max_tokens":8`
		res = request("/chat/completions", body+"}")
		raw, _ = io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || !strings.Contains(string(raw), id) || !strings.Contains(string(raw), "choices") {
			t.Fatal(id, string(raw), a.Logs())
		}
		res = request("/chat/completions", body+`,"stream":true}`)
		scan := bufio.NewScanner(res.Body)
		done := false
		for scan.Scan() {
			if scan.Text() == "data: [DONE]" {
				done = true
			}
		}
		res.Body.Close()
		if !done {
			t.Fatal("missing SSE terminator", id)
		}
	}
	call(t, a, runtime, "POST", data{"action": "disable"})
	call(t, a, "/api/inference/unload", "POST", data{"model_path": file})
	req["stream"] = false
	if raw := call(t, a, "/api/inference/chat/completions", "POST", req); !strings.Contains(raw, "choices") {
		t.Fatal(raw)
	}
	call(t, a, runtime, "PUT", data{"python": os.Getenv("BQTRAIN_MLX_PYTHON"), "idle_seconds": 1})
	deadline := time.Now().Add(4 * time.Second)
	for a.State().ModelCount > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if a.State().ModelCount != 0 {
		t.Fatal("processes still resident")
	}
	// The session must still support a local-only scheduled task after expiry.
	call(t, a, runtime, "PUT", data{"python": os.Getenv("BQTRAIN_MLX_PYTHON"), "idle_seconds": 0})
	call(t, a, "/api/chat/threads", "POST", data{"id": "mlx-test", "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8, "temperature": 0}})
	task := taskPost(t, a, "", data{"title": "MLX", "prompt": "apple", "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}, "threadId": "mlx-test", "model": mlx, "allowModelLoad": true, "notify": "none"}, 201)
	id := task["id"].(string)
	taskPost(t, a, "/"+id+"/run", data{"loadModel": true}, 202)
	if result := awaitTask(t, a, id); result["threadId"] != "mlx-test" || a.State().PID != 0 || a.State().ModelCount != 1 {
		t.Fatal(result)
	}

}

func TestRuntimeBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_MLX") == "" || os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires synthetic MLX and Playwright")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	a := localApp(t, t.TempDir(), hostenv.Config{})
	call(t, a, "/api/hub/scan-folders", "POST", data{"path": os.Getenv("BQ_NATIVE_MLX")})
	call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"maxTokens": 8}})
	browserFixture(t, a, "runtime")
	if a.State().PID != 0 {
		t.Fatal("unexpected training worker process")
	}
}
