package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

type data = map[string]any

func localApp(t *testing.T, root string, cfg studio.Config) *App {
	t.Helper()
	a := newApp(root)
	a.ctx = t.Context()
	if e := a.Configure(cfg); e != nil {
		t.Fatal(e)
	}
	if e := a.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := a.Stop(); e != nil {
			t.Error(e)
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for a.State().Phase != "running" {
		if time.Now().After(deadline) || a.State().Phase == "error" {
			t.Fatal(a.State().Error, a.Logs())
		}
		time.Sleep(time.Millisecond * 10)
	}
	return a
}

func requestLocal(base, path, method string, m data, explicit bool) (int, string) {
	var body io.Reader
	if m != nil {
		raw, _ := json.Marshal(m)
		body = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, base+path, body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	if explicit {
		req.Header.Set("X-BQ-Studio", "1")
	}
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		return 0, e.Error()
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(raw)
}

func call(t *testing.T, a *App, path, method string, m data) string {
	t.Helper()
	status, raw := requestLocal(a.State().Base, path, method, m, false)
	if status != 200 {
		t.Fatalf("%s: %d %s\n%v", path, status, raw, a.Logs())
	}
	return raw
}

func TestNativeCold(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, root, studio.Config{})
	for _, p := range []string{
		"system",
		"system/live",
		"system/hardware",
		"inference/status",
		"inference/models",
		"inference/loaded-models",
		"inference/load-progress",
		"chat/settings",
		"chat/threads",
		"chat/projects",
		"library",
		"hub/datasets/local",
		"hub/datasets/cached",
		"hub/datasets/active-downloads",
		"data-recipe/recipes",
		"inference/media/catalog",
		"hub/local",
		"hub/active-downloads",
		"hub/cached-gguf",
		"hub/unsloth-models",
		"hub/cached-models",
		"providers/",
		"rag/knowledge-bases",
		"mcp/servers/",
		"settings/hub",
		"llama/backend", "scheduled-tasks", "scheduled-tasks/runs",
	} {
		call(t, a, "/api/"+p, "GET", nil)
	}
	call(t, a, "/api/settings/hub/source", "PUT", data{"source": "modelscope"})
	if !strings.Contains(call(t, a, "/api/health", "GET", nil), "modelscope") {
		t.Fatal("ModelScope source lost")
	}
	for _, p := range []string{"train/status", "train/diffusion/status", "export/status", "inference/unknown"} {
		status, _ := requestLocal(a.State().Base, "/api/"+p, "GET", nil, false)
		if status != 503 {
			t.Fatal(p, status)
		}
	}
	if len(a.Logs()) != 0 || a.State().PID != 0 {
		t.Fatal(a.Logs())
	}
	for range 2 {
		if e := a.StartStudio(); e == nil {
			t.Fatal("unexpected Studio")
		}
	}
	if a.State().Phase != "running" {
		t.Fatal(a.State())
	}
	call(t, a, "/api/chat/threads", "POST", data{"id": "t", "title": "聊天", "modelType": "base", "createdAt": 1})
	call(t, a, "/api/chat/threads/t/messages/u", "PUT", data{"id": "u", "threadId": "t", "createdAt": 1, "role": "user", "content": []data{{"type": "text", "text": "问题"}}})
	call(t, a, "/api/chat/threads/t/fork", "POST", data{"messageId": "u", "newThreadId": "fork"})
	if !strings.Contains(call(t, a, "/api/chat/threads/fork/messages", "GET", nil), "问题") {
		t.Fatal("fork missing")
	}
	if e := a.Stop(); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, studio.Config{})
	if !strings.Contains(call(t, a, "/api/chat/threads/t/messages", "GET", nil), "问题") {
		t.Fatal("lost history")
	}
}

func TestNativeEngine(t *testing.T) {
	file := os.Getenv("BQ_NATIVE_FIXTURE")
	dir := os.Getenv("BQ_NATIVE_ENGINE")
	if file == "" || dir == "" {
		t.Skip("requires small isolated GGUF and llama-server")
	}
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, root, studio.Config{LlamaDir: dir})
	call(t, a, "/api/hub/scan-folders", "POST", data{"path": file})
	if !strings.Contains(call(t, a, "/api/hub/local", "GET", nil), file) {
		t.Fatal("not inventoried")
	}
	call(t, a, "/api/settings/openai-auto-switch/overrides", "PUT", data{"model_id": file, "max_seq_length": 512, "n_batch": 128, "n_ubatch": 64})
	load := data{"model_path": file, "require_idle": true, "use_saved_settings": true}
	call(t, a, "/api/inference/validate", "POST", load)
	if x := call(t, a, "/api/inference/load", "POST", load); !strings.Contains(x, `"context_length":512`) {
		t.Fatal(x)
	}
	req := data{"model": file, "messages": []data{{"role": "user", "content": "apple"}}, "stream": true, "temperature": 0, "max_tokens": 8, "enable_tools": false}
	t.Log(call(t, a, "/api/inference/chat/count_tokens", "POST", req))
	raw := call(t, a, "/api/inference/chat/completions", "POST", req)
	if !strings.Contains(raw, "[DONE]") || !strings.Contains(raw, "completion_tokens") {
		t.Fatal(raw)
	}
	req["stream"] = false
	if raw = call(t, a, "/v1/chat/completions", "POST", req); !strings.Contains(raw, "choices") {
		t.Fatal(raw)
	}
	call(t, a, "/api/chat/threads", "POST", data{"id": "t", "title": "聊天", "modelType": "base", "createdAt": 1})
	call(t, a, "/api/chat/threads/t/messages/u", "PUT", data{"id": "u", "threadId": "t", "createdAt": 1, "role": "user", "content": []data{{"type": "text", "text": "apple"}}})
	call(t, a, "/api/inference/chat-runs", "POST", data{"threadId": "t", "runId": "r", "assistantMessageId": "a", "userMessageId": "u", "requestPayload": req})
	raw = call(t, a, "/api/inference/chat-runs/r/events?after=0", "POST", data{})
	if !strings.Contains(raw, `"status":"completed"`) || !strings.Contains(raw, "completion_tokens") {
		t.Fatal(raw)
	}
	t.Log(call(t, a, "/api/chat/threads/t/messages/a", "GET", nil))
	if !strings.Contains(call(t, a, "/api/system/live", "GET", nil), "llama-server") {
		t.Fatal("missing process")
	}
	// Cancel a real asynchronous turn. The gateway must settle its message
	// before returning the terminal event to the browser.
	req["max_tokens"] = 512
	call(t, a, "/api/inference/chat-runs", "POST", data{"threadId": "t", "runId": "stop", "assistantMessageId": "cancelled", "userMessageId": "u", "requestPayload": req})
	call(t, a, "/api/inference/chat-runs/stop/cancel", "POST", data{})
	if res := call(t, a, "/api/inference/chat-runs/stop/events", "POST", data{}); !strings.Contains(res, `"status":"cancelled"`) {
		t.Fatal(res)
	}
	if raw := call(t, a, "/api/chat/threads/t/messages/cancelled", "GET", nil); !strings.Contains(raw, `"reason":"cancelled"`) {
		t.Fatal(raw)
	}
	other := filepath.Join(root, "other-F16.gguf")
	if err := os.Symlink(file, other); err != nil {
		t.Fatal(err)
	}
	call(t, a, "/api/llama/backend", "POST", data{"backend": "cpu"})
	switched := data{"model_path": other, "max_seq_length": 512, "expected_resident": []any{file, nil}}
	call(t, a, "/api/inference/load", "POST", switched)
	if code, _ := requestLocal(a.State().Base, "/api/inference/load", "POST", switched, false); code == 200 {
		t.Fatal("stale resident accepted")
	}
	call(t, a, "/api/inference/unload", "POST", switched)
	if raw := call(t, a, "/api/inference/status", "GET", nil); !strings.Contains(raw, `"loaded":false`) {
		t.Fatal(raw)
	}
	if a.State().PID != 0 || a.State().Python != "" || len(a.Logs()) > 0 {
		t.Fatal(a.Logs())
	}
}

func TestNativeLazyStudio(t *testing.T) {
	if os.Getenv("BQ_NATIVE_STUDIO") != "1" {
		t.Skip("requires a Studio installation")
	}
	root := t.TempDir()
	a := localApp(t, root, studio.Config{LlamaDir: os.Getenv("BQ_NATIVE_ENGINE")})
	call(t, a, "/api/chat/threads", "POST", data{"id": "t", "title": "native-history", "modelType": "base", "createdAt": 10000, "updatedAt": 10000})
	call(t, a, "/api/settings/hugging-face-token", "PUT", data{"token": "hf_synthetic_test_only"})
	base := a.State().Base
	var wg sync.WaitGroup
	for _, p := range []string{"train/status", "export/status", "hub/datasets/local", "train/diffusion/status"} {
		wg.Go(func() {
			if err := a.StartStudio(); err != nil {
				t.Error(err)
				return
			}
			status, raw := requestLocal(base, "/api/"+p, "GET", nil, true)
			if status != 200 {
				t.Errorf("%s HTTP %d %.200s", p, status, raw)
			} else {
				t.Logf("%s %.140s", p, raw)
			}
		})
	}
	wg.Wait()
	if a.State().PID == 0 || a.State().Phase != "running" || strings.Count(strings.Join(a.Logs(), "\n"), "正在按需启动 Studio") != 1 {
		t.Fatal(a.State().Phase, a.Logs())
	}
	if !strings.Contains(call(t, a, "/api/chat/threads", "GET", nil), "native-history") {
		t.Fatal("history not shared")
	}
	if !strings.Contains(call(t, a, "/api/settings/hugging-face-token", "GET", nil), `"has_token":true`) {
		t.Fatal("token not shared")
	}
	call(t, a, "/api/settings/hugging-face-token", "DELETE", nil)
	call(t, a, "/api/chat/threads/t/messages/u", "PUT", data{"id": "u", "threadId": "t", "role": "user", "content": []data{{"type": "text", "text": "studio-question"}}, "createdAt": 10001})
	if file := os.Getenv("BQ_NATIVE_FIXTURE"); file != "" {
		call(t, a, "/api/inference/load", "POST", data{"model_path": file, "max_seq_length": 512})
		call(t, a, "/api/inference/chat-runs", "POST", data{
			"threadId":           "t",
			"runId":              "warm",
			"assistantMessageId": "a",
			"userMessageId":      "u",
			"requestPayload":     data{"model": file, "messages": []data{{"role": "user", "content": "apple"}}, "temperature": 0, "max_tokens": 8},
		})
		if res := call(t, a, "/api/inference/chat-runs/warm/events?after=1", "POST", data{}); !strings.Contains(res, `"status":"completed"`) || strings.Contains(res, `"seq":1,`) {
			t.Fatal(res)
		}
		if raw := call(t, a, "/api/chat/threads/t/messages/a", "GET", nil); !strings.Contains(raw, `"generationSettled":true`) {
			t.Fatal(raw)
		}
	}
	// Treat the isolated Studio as an independently managed remote. Closing
	// the second desktop session must leave the owner's real process intact.
	key, e := os.ReadFile(filepath.Join(root, "local.key"))
	if e != nil {
		t.Fatal(e)
	}
	remote := remoteApp(t, t.TempDir(), a.State().Origin, "unsloth", string(key))
	if raw := call(t, remote, "/api/chat/threads/t/messages", "GET", nil); !strings.Contains(raw, "studio-question") {
		t.Fatal("remote did not read Studio history")
	}
	for _, path := range []string{"export/status", "export/logs", "train/status", "hub/datasets/local"} {
		call(t, remote, "/api/"+path, "GET", nil)
	}
	if e = remote.Stop(); e != nil {
		t.Fatal(e)
	}
	call(t, a, "/api/export/status", "GET", nil)
	if e := a.Stop(); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, studio.Config{})
	if raw := call(t, a, "/api/chat/threads/t/messages", "GET", nil); !strings.Contains(raw, "studio-question") || a.State().PID != 0 {
		t.Fatal(raw)
	}
	if e := a.Stop(); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(filepath.Join(root, "local.key")); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, studio.Config{})
	if code, _ := requestLocal(a.State().Base, "/api/scheduled-tasks", "GET", nil, true); code != 401 || !a.State().OwnerLocked {
		t.Fatal("protected tasks are not locked", code)
	}
	if code, raw := requestLocal(a.State().Base, "/api/chat/threads", "GET", nil, false); code != 401 || strings.Contains(raw, "native-history") || a.State().PID != 0 {
		t.Fatal(code, raw)
	}

}

func TestNativeBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("set BQ_NATIVE_PLAYWRIGHT to a Playwright module path")
	}
	file, dir := os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	node, e := exec.LookPath("node")
	if e != nil {
		t.Fatal(e)
	}
	env := os.Environ()
	info, e := os.Stat(file)
	if e != nil || info.Size() > 16<<20 {
		t.Fatal("expected a small GGUF fixture")
	}
	payload, e := os.ReadFile(file)
	if e != nil {
		t.Fatal(e)
	}
	const repo = "test/BQ-Tiny-GGUF"
	const name = "BQ-Tiny-F16.gguf"
	item := data{
		"id":       repo,
		"sha":      "c0ffee00",
		"tags":     []string{"gguf"},
		"siblings": []data{{"rfilename": name, "size": len(payload), "lfs": data{"sha256": fmt.Sprintf("%x", sha256.Sum256(payload))}}},
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			json.NewEncoder(w).Encode([]data{item})
		case "/api/models/" + repo:
			json.NewEncoder(w).Encode(item)
		case "/" + repo + "/resolve/c0ffee00/" + name:
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(payload))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mock.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, t.TempDir(), studio.Config{LlamaDir: dir})
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": mock.URL})
	call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"maxTokens": 8}})
	raw, _ := json.Marshal(a.State())
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "scripts/smoke_native.cjs")
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(raw)
	out, e := cmd.CombinedOutput()
	t.Log(strings.ReplaceAll(string(out), a.State().Base, "<gateway>"))
	if e != nil {
		t.Fatal(e)
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal(fmt.Sprint(a.Logs()))
	}
}

func parse(t *testing.T, raw string) data {
	t.Helper()
	var m data
	if e := json.Unmarshal([]byte(raw), &m); e != nil {
		t.Fatalf("invalid JSON %.120s", raw)
	}
	return m
}

func TestNativeDownload(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	a := localApp(t, root, studio.Config{})
	const repo = "test/demo-GGUF"
	const sha = "aabbccdd11223344"
	payload := []byte("GGUF" + strings.Repeat("contents", 32768))
	digest := fmt.Sprintf("%x", sha256.Sum256(payload))
	const first = "Q4_K_M/Tiny-Q4_K_M-00001-of-00002.gguf"
	const second = "Q4_K_M/Tiny-Q4_K_M-00002-of-00002.gguf"
	const proj = "mmproj-F16.gguf"
	var resumed, interrupted atomic.Bool
	hf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hf_fixture_only" {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/models" {
			w.Header().Set("Link", `<https://example.org/api/models?cursor=next>; rel="next"`)
			fmt.Fprint(w, `[{"id":"test/demo-GGUF"}]`)
			return
		}
		if r.URL.Path == "/api/models/"+repo {
			var files []data
			for _, name := range []string{first, second, proj, "Tiny-Q8_0.gguf"} {
				hash := digest
				if strings.Contains(name, "Q8_0") {
					hash = strings.Repeat("0", 64)
				}
				files = append(files, data{"rfilename": name, "size": len(payload), "lfs": data{"sha256": hash}})
			}
			json.NewEncoder(w).Encode(data{"sha": sha, "siblings": files})
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/"+repo+"/resolve/"+sha+"/") {
			w.WriteHeader(404)
			return
		}
		if strings.HasSuffix(r.URL.Path, proj) && !interrupted.Swap(true) {
			w.Write(payload[:65536])
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		if r.Header.Get("Range") == "bytes=65536-" {
			resumed.Store(true)
		}
		http.ServeContent(w, r, r.URL.Path, time.Time{}, bytes.NewReader(payload))
	}))
	defer hf.Close()
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": hf.URL})
	call(t, a, "/api/settings/hugging-face-token", "PUT", data{"token": "hf_fixture_only"})
	if !strings.Contains(call(t, a, "/api/hub/proxy/native/api/models?search=test", "GET", nil), repo) {
		t.Fatal("search failed")
	}
	if !strings.Contains(call(t, a, "/api/hub/gguf-variants?repo_id="+repo, "GET", nil), "Q4_K_M") {
		t.Fatal("variant missing")
	}
	const base = "/api/hub/"
	input := data{"repo_id": repo, "gguf_variant": "Q4_K_M"}
	start := func() data { return parse(t, call(t, a, base+"download", "POST", input)) }
	wait := func(q string, match func(data) bool) data {
		deadline := time.Now().Add(8 * time.Second)
		for {
			res := parse(t, call(t, a, base+"download-status?repo_id="+repo+"&gguf_variant="+q, "GET", nil))
			if match(res) {
				return res
			}
			if time.Now().After(deadline) {
				t.Fatalf("timed out: %v", res)
			}
			time.Sleep(15 * time.Millisecond)
		}
	}
	firstJob := start()
	wait("Q4_K_M", func(v data) bool { return int(v["downloaded_bytes"].(float64))%len(payload) == 65536 })
	cancel := data{"repo_id": repo, "gguf_variant": "Q4_K_M", "generation": firstJob["generation"]}
	call(t, a, base+"download/cancel", "POST", cancel)
	wait("Q4_K_M", func(v data) bool { return v["state"] == "cancelled" })
	if e := a.Stop(); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, studio.Config{})
	if v := start(); v["generation"] == firstJob["generation"] {
		t.Fatal("stale generation")
	}
	if code, _ := requestLocal(a.State().Base, base+"download/cancel", "POST", cancel, false); code == 200 {
		t.Fatal("stale cancel accepted")
	}
	done := wait("Q4_K_M", func(v data) bool { return v["state"] != "running" })
	if done["state"] != "complete" || done["downloaded_bytes"] != float64(3*len(payload)) || !resumed.Load() {
		t.Fatal(done, resumed.Load())
	}
	input["gguf_variant"] = "Q8_0"
	start()
	bad := wait("Q8_0", func(v data) bool { return v["state"] != "running" })
	if bad["state"] != "error" || !strings.Contains(fmt.Sprint(bad["error"]), "SHA-256") {
		t.Fatal(bad)
	}
	if !strings.Contains(call(t, a, base+"cached-gguf", "GET", nil), "00001-of-00002") {
		t.Fatal("cache missing")
	}
	cache := filepath.Join(root, "huggingface/hub/models--test--demo-GGUF")
	target := data{"repo_id": repo, "cache_path": cache, "variant": "Q4_K_M"}
	call(t, a, base+"delete-impact", "POST", target)
	call(t, a, base+"delete-cached", "DELETE", target)
	for _, n := range []string{first, second} {
		if _, e := os.Stat(filepath.Join(cache, "snapshots", sha, n)); !os.IsNotExist(e) {
			t.Fatal("shard retained", n)
		}
	}
	if _, e := os.Stat(filepath.Join(cache, "snapshots", sha, proj)); e != nil {
		t.Fatal("companion was removed", e)
	}
	if len(a.Logs()) > 0 {
		t.Fatal(a.Logs())
	}
}

func TestNativeRemote(t *testing.T) {
	var calls atomic.Int32
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/login" {
			fmt.Fprint(w, `{"access_token":"fixture","refresh_token":"fixture"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer fixture" {
			w.WriteHeader(403)
			return
		}
		calls.Add(1)
		fmt.Fprint(w, `{"remote":true}`)
	}))
	defer remote.Close()
	root := t.TempDir()
	a := remoteApp(t, root, remote.URL, "user", "mock")
	for _, p := range []string{"inference/status", "hub/local", "system", "train/status", "export/status", "scheduled-tasks", "scheduled-tasks/runs", "hub/modelscope/api/models?search=test", "hub/modelscope/api/models/test/demo?blobs=true"} {
		if raw := call(t, a, "/api/"+p, "GET", nil); !strings.Contains(raw, "remote") {
			t.Fatal(raw)
		}
	}
	if calls.Load() != 9 {
		t.Fatal(calls.Load())
	}
	if _, e := os.Stat(filepath.Join(root, "studio")); !os.IsNotExist(e) {
		t.Fatal("remote touched local workspace")
	}
}

func TestNativePublicHub(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PUBLIC_HUB") != "1" {
		t.Skip("requires public HF metadata access")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	a := localApp(t, t.TempDir(), studio.Config{})
	const repo = "unsloth/Qwen3-0.6B-GGUF"
	if !strings.Contains(call(t, a, "/api/hub/proxy/native/api/models?author=unsloth&search=Qwen3-0.6B-GGUF&limit=8", "GET", nil), repo) {
		t.Fatal("missing result")
	}
	if !strings.Contains(call(t, a, "/api/hub/proxy/native/api/models/"+repo+"?blobs=true", "GET", nil), "siblings") {
		t.Fatal("missing file list")
	}
	if !strings.Contains(call(t, a, "/api/hub/gguf-variants?repo_id="+repo, "GET", nil), "Q4_K_M") {
		t.Fatal("missing variant")
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal(a.Logs())
	}
}

func remoteApp(t *testing.T, root, origin, user, password string) *App {
	t.Helper()
	a := newApp(root)
	a.ctx = t.Context()
	if e := a.Configure(studio.Config{Remote: origin}); e != nil {
		t.Fatal(e)
	}
	if e := a.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = a.Stop() })
	for i := 0; i < 200 && a.State().Phase != "login"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if e := a.Login(user, password); e != nil {
		t.Fatal(e)
	}
	return a
}
