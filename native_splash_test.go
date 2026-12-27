//go:build darwin && arm64

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// Opt in only with disposable local fixtures. No Hub, training environment or provider.
func splashFixture(t *testing.T) (*App, string) {
	t.Helper()
	target := os.Getenv("BQ_SPLASH_TARGET")
	if target == "" || os.Getenv("BQ_SPLASH_DRAFT") == "" || os.Getenv("BQ_SPLASH_CLI") == "" {
		t.Skip("requires synthetic Splash fixtures")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	a := localApp(t, t.TempDir(), hostenv.Config{})
	call(t, a, "/api/hub/scan-folders", "POST", data{"path": target})
	return a, target
}

func TestSplashInference(t *testing.T) {
	a, target := splashFixture(t)
	const rt = "/api/settings/native-runtime"
	call(t, a, rt, "PUT", data{"idle_seconds": 0, "splash": os.Getenv("BQ_SPLASH_CLI")})
	if probe := parse(t, call(t, a, rt, "POST", data{"action": "probe_splash"})); probe["splash_version"] == nil {
		t.Fatal("probe failed")
	}
	prefs := data{"model_id": target, "engine": "splash", "max_seq_length": 4096, "n_parallel": 1, "splash_memory_gib": 24, "splash_draft": os.Getenv("BQ_SPLASH_DRAFT")}
	call(t, a, "/api/settings/openai-auto-switch/overrides", "PUT", prefs)
	if !strings.Contains(call(t, a, "/api/inference/models", "GET", nil), `"engine":"splash"`) {
		t.Fatal("saved engine missing")
	}
	load := data{"model_path": target, "use_saved_settings": true}
	call(t, a, "/api/inference/validate", "POST", load)
	// Cancel a cold load by request id, then retry through the same gateway.
	cancelled := make(chan int, 1)
	go func() {
		code, _ := requestLocal(a.State().Base, "/api/inference/load", "POST", data{"model_path": target, "use_saved_settings": true, "load_request_id": "cold"}, false)
		cancelled <- code
	}()
	until := time.Now().Add(8 * time.Second)
	for time.Now().Before(until) {
		if strings.Contains(call(t, a, "/api/inference/load-progress", "GET", nil), "loading_weights") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	call(t, a, "/api/inference/unload", "POST", data{"model_path": target, "cancel_load_request_id": "cold"})
	if <-cancelled == 200 || a.State().ModelCount != 0 {
		t.Fatal("cancelled worker became resident")
	}
	row := parse(t, call(t, a, "/api/inference/load", "POST", load))
	if row["engine"] != "splash" || row["context_length"] != float64(4096) || row["context_estimated"] != false || a.State().PID != 0 {
		t.Fatal(row)
	}
	req := data{"model": target, "messages": []data{{"role": "user", "content": "apple"}}, "temperature": 0, "max_tokens": 8, "enable_thinking": false, "repetition_penalty": 1.1}
	if result := parse(t, call(t, a, "/api/inference/chat/count_tokens", "POST", req)); result["input_tokens"].(float64) <= 0 {
		t.Fatal(result)
	}
	result := parse(t, call(t, a, "/api/inference/chat/completions", "POST", req))
	if result["usage"].(data)["completion_tokens"] != float64(8) {
		t.Fatal(result)
	}
	t.Log("Splash timings", result["timings"], "planned bytes", row["estimated_bytes"])
	req["stream"] = true
	if raw := call(t, a, "/api/inference/chat/completions", "POST", req); !strings.Contains(raw, "[DONE]") || !strings.Contains(raw, "predicted_per_second") {
		t.Fatal(raw)
	}
	cfg := parse(t, call(t, a, rt, "POST", data{"action": "enable", "authorize": true, "port": 0}))
	req["model"] = cfg["models"].([]any)[0].(data)["api_id"]
	delete(req, "enable_thinking")
	delete(req, "repetition_penalty")
	for _, stream := range []bool{false, true} {
		req["stream"] = stream
		body, _ := json.Marshal(req)
		request, _ := http.NewRequest("POST", cfg["url"].(string)+"/chat/completions", strings.NewReader(string(body)))
		request.Header.Set("Authorization", "Bearer "+cfg["key"].(string))
		res, e := http.DefaultClient.Do(request)
		if e != nil {
			t.Fatal(e)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != 200 || strings.Contains(string(raw), target) || strings.Contains(string(raw), "local/bq-") || !strings.Contains(string(raw), "choices") || stream && !strings.Contains(string(raw), "[DONE]") {
			t.Fatal(string(raw))
		}
	}
	call(t, a, rt, "POST", data{"action": "disable"})
	call(t, a, rt, "PUT", data{"idle_seconds": 1})
	deadline := time.Now().Add(7 * time.Second)
	for a.State().ModelCount > 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if a.State().ModelCount > 0 {
		t.Fatal("idle model not released")
	}
	call(t, a, rt, "PUT", data{"idle_seconds": 0})
	call(t, a, "/api/chat/threads", "POST", data{"id": "splash-test", "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8, "temperature": 0}})
	task := taskPost(t, a, "", data{"title": "Splash", "prompt": "apple", "reasoningEffort": "off", "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}, "threadId": "splash-test", "model": target, "allowModelLoad": true, "notify": "none"}, 201)
	id := task["id"].(string)
	taskPost(t, a, "/"+id+"/run", data{"loadModel": true}, 202)
	deadline = time.Now().Add(2 * time.Minute)
	for a.State().ModelCount == 0 && time.Now().Before(deadline) {
		status := parse(t, call(t, a, "/api/scheduled-tasks/"+id, "GET", nil))
		if last, ok := status["lastRun"].(data); ok && last["status"] == "failed" {
			t.Fatal(last)
		}
		time.Sleep(250 * time.Millisecond)
	}
	if run := awaitTask(t, a, id); run["threadId"] != "splash-test" || a.State().PID != 0 || a.State().ModelCount != 1 {
		t.Fatal(run)
	}
	call(t, a, "/api/inference/unload", "POST", data{"model_path": target})
}

// Serve only synthetic weights over loopback. The first transfer stalls
// after a prefix so the browser can cancel and resume by request ID.
func splashLoopback(t *testing.T, a *App) {
	t.Helper()
	const repo = "incoai/Qwen3.8-27B-DFlash2"
	var entries []data
	dir := os.Getenv("BQ_SPLASH_DRAFT")
	for _, name := range []string{"config.json", "model.safetensors"} {
		f, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, data{"rfilename": name, "size": n, "lfs": data{"sha256": fmt.Sprintf("%x", h.Sum(nil))}})
	}
	var transfers atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected credential")
		}
		switch r.URL.Path {
		case "/api/models/" + repo:
			json.NewEncoder(w).Encode(data{"sha": "c0ffee00", "siblings": entries})
		case "/" + repo + "/resolve/c0ffee00/config.json":
			http.ServeFile(w, r, filepath.Join(dir, "config.json"))
		case "/" + repo + "/resolve/c0ffee00/model.safetensors":
			switch transfers.Add(1) {
			case 2: // Leave the KeepAlive page during the resumed transfer.
				<-r.Context().Done()
				return
			case 1:
				f, _ := os.Open(filepath.Join(dir, "model.safetensors"))
				defer f.Close()
				io.CopyN(w, f, 1<<20)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
				return
			}
			if r.Header.Get("Range") == "" {
				t.Error("expected resumed draft")
			}
			http.ServeFile(w, r, filepath.Join(dir, "model.safetensors"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(func() {
		mock.CloseClientConnections()
		mock.Close()
		if n := transfers.Load(); n != 3 {
			t.Errorf("draft transfers %d", n)
		}
	})
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": mock.URL})
}
func installTestSplash(t *testing.T) {
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".local", "bin")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nexec '" + strings.ReplaceAll(os.Getenv("BQ_SPLASH_CLI"), "'", "'\\''") + "' \"$@\"\n"
	if err = os.WriteFile(filepath.Join(dir, "splash"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
}

func TestSplashBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright")
	}
	a, _ := splashFixture(t)
	installTestSplash(t)
	splashLoopback(t, a)
	call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"maxTokens": 128, "temperature": 0}})
	browserFixture(t, a, "splash")
	if a.State().PID != 0 || a.State().ModelCount != 0 {
		t.Fatal("unexpected training worker or resident process")
	}
}

// A second format and a real llama-server can coexist. Check both dispatch
// directions and ensure that retiring Splash leaves the other model usable.
func TestSplashAlongsideGGUF(t *testing.T) {
	gguf, other, dir := os.Getenv("BQ_SPLASH_GGUF"), os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	if gguf == "" || other == "" || dir == "" || os.Getenv("BQ_SPLASH_CLI") == "" || os.Getenv("BQ_SPLASH_DRAFT") == "" {
		t.Skip("requires synthetic GGUF fixtures and both CLIs")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	a := localApp(t, t.TempDir(), hostenv.Config{LlamaDir: dir})
	call(t, a, "/api/settings/native-runtime", "PUT", data{"idle_seconds": 0, "splash": os.Getenv("BQ_SPLASH_CLI")})
	call(t, a, "/api/inference/load", "POST", data{"model_path": other, "max_seq_length": 512})
	opts := data{"engine": "splash", "splash_draft": os.Getenv("BQ_SPLASH_DRAFT"), "model_path": gguf, "max_seq_length": 4096, "n_parallel": 1, "splash_memory_gib": 24, "alongside": true}
	row := parse(t, call(t, a, "/api/inference/load", "POST", opts))
	if row["engine"] != "splash" || row["is_gguf"] != true || a.State().ModelCount != 2 || a.State().PID != 0 {
		t.Fatal(row)
	}
	for _, model := range []string{gguf, other} {
		reply := parse(t, call(t, a, "/api/inference/chat/completions", "POST", data{"model": model, "messages": []data{{"role": "user", "content": "hi"}}, "max_tokens": 8, "temperature": 0}))
		if reply["usage"].(data)["completion_tokens"] == nil {
			t.Fatal(reply)
		}
		t.Log(model, reply["timings"])
		call(t, a, "/api/inference/unload", "POST", data{"model_path": model})
	}
}
