//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestProviderBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	node, e := exec.LookPath("node")
	if e != nil {
		t.Fatal(e)
	}
	env := os.Environ()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("OLLAMA_MODELS", "")
	var failed atomic.Bool
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"demo-model"}]}`)
			return
		}
		if r.URL.Path != "/v1/chat/completions" {
			t.Error("unknown provider path")
			w.WriteHeader(400)
			return
		}
		var m data
		json.NewDecoder(r.Body).Decode(&m)
		if m["stream"] != true {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
			return
		}
		messages := m["messages"].([]any)
		last := messages[len(messages)-1].(data)
		if last["content"] == "retry fixture" && !failed.Swap(true) {
			w.WriteHeader(429)
			return
		}
		if last["content"] == "cancel fixture" {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial fixture\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(20 * time.Second):
				t.Error("provider still running")
			}
			return
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s-answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n", m["model"])
	}))
	defer endpoint.Close()
	a := localApp(t, t.TempDir(), hostenv.Config{})
	if a.State().Python != "" {
		t.Fatal("found Python")
	}
	raw, _ := json.Marshal(a.State())
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "scripts/smoke_native.cjs", "providers")
	cmd.Env = append(env, "BQ_TEST_ENDPOINT="+endpoint.URL+"/v1")
	cmd.Stdin = bytes.NewReader(raw)
	out, e := cmd.CombinedOutput()
	t.Log(strings.ReplaceAll(string(out), a.State().Base, "<gateway>"))
	if e != nil || a.State().PID != 0 {
		t.Fatal(e)
	}
}

func TestMediaProviderBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 32, 32))); err != nil {
		t.Fatal(err)
	}
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"chat","magpie_label":"Chat","modalities":{"input":["image","video"],"output":["text"]}}]}`)
		case "/mcp/magpie/image":
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[
				{"name":"generate_image","inputSchema":{"properties":{"model":{"enum":["demo/paint","demo/draw"]}}}},
				{"name":"generate_video","inputSchema":{"properties":{"model":{"enum":["demo/movie"]}}}}
			]}}`)
		case "/v1/images/generations":
			var m data
			if json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != "demo/draw" || m["prompt"] != "fixture" {
				t.Error("wrong image selection", m)
			}
			json.NewEncoder(w).Encode(data{"data": []data{{"b64_json": pic.Bytes()}}})
		default:
			t.Error("unexpected provider request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer endpoint.Close()
	a := localApp(t, t.TempDir(), hostenv.Config{})
	call(t, a, "/api/providers/", "POST", data{"provider_type": "custom", "api_type": "responses", "base_url": endpoint.URL + "/v1", "display_name": "magpie", "models": []string{"chat"}})
	browserFixture(t, a, "media-provider")
}

func TestNativeProviderLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	const secret = "synthetic-token-only"
	var calls atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("credential crossed endpoint") }))
	defer trap.Close()
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wantHeader := ""
		if strings.HasPrefix(r.URL.Path, "/v1/") {
			wantHeader = "yes"
		}
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Fixture") != wantHeader {
			t.Error("credential or header scope incorrect")
		}
		switch r.URL.Path {
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"fixture/model:one"},{"id":"fixture/model:one"}]}`)
		case "/v1/chat/completions":
			var m data
			json.NewDecoder(r.Body).Decode(&m)
			if m["provider_id"] != nil || m["thread_id"] != nil || m["model"] != "fixture/model:one" {
				t.Error("bad model or leaked local routing metadata")
			}
			if m["stream"] == true {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"answer\"}}]}\n\ndata: [DONE]\n\n")
				return
			}
			calls.Add(1)
			fmt.Fprint(w, `{"choices":[{"message":{"content":"answer"}}]}`)
		case "/redirect/models":
			http.Redirect(w, r, trap.URL, 307)
		default:
			w.WriteHeader(403)
			fmt.Fprint(w, secret)
		}
	}))
	defer endpoint.Close()
	a := localApp(t, root, hostenv.Config{})
	envelope, e := a.EncryptCredential(secret)
	if e != nil || strings.Contains(envelope, secret) {
		t.Fatal("bad envelope")
	}
	const providers = "/api/providers/"
	body := data{"display_name": "mock", "base_url": endpoint.URL + "/v1", "provider_type": "custom", "encrypted_api_key": envelope, "extra_headers": data{"X-Fixture": "yes"}, "manual_models": []string{"fixture/model:one"}}
	p := parse(t, call(t, a, providers, "POST", body))
	id := p["id"].(string)
	if p["has_api_key"] != true || p["native"] != true {
		t.Fatal(p)
	}
	for _, path := range []string{"", id} {
		if raw := call(t, a, providers+path, "GET", nil); strings.Contains(raw, secret) || strings.Contains(raw, envelope) {
			t.Fatal("secret in response")
		}
	}
	if e = a.Stop(); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, hostenv.Config{})
	if a.State().OwnerLocked || a.State().Python != "" {
		t.Fatal("unexpected login or Python")
	}
	probe := data{"provider_id": id}
	if strings.Count(call(t, a, providers+"models", "POST", probe), "fixture/model:one") != 1 {
		t.Fatal("sync")
	}
	for _, tc := range []struct {
		path, method string
		input        data
	}{
		{"models", "POST", data{"provider_id": id, "base_url": trap.URL}},
		{"test", "POST", data{"provider_id": id, "base_url": trap.URL}},
		{id, "PUT", data{"base_url": trap.URL}},
		{id, "PUT", data{"extra_headers": data{"Authorization": "blocked"}}},
		{id, "PUT", data{"encrypted_api_key": envelope}},
	} {
		if status, raw := requestLocal(a.State().Base, providers+tc.path, tc.method, tc.input, true); status != 400 || strings.Contains(raw, secret) {
			t.Fatal(tc.path, status)
		}
	}
	model := "external::" + id + "::fixture%2Fmodel%3Aone"
	input := data{"provider_id": id, "external_model": "fixture/model:one", "messages": []data{{"role": "user", "content": "Hi"}}, "stream": true}
	call(t, a, providers+id, "PUT", data{"is_enabled": false})
	if code, _ := requestLocal(a.State().Base, "/api/inference/chat/completions", "POST", input, false); code != 400 {
		t.Fatal("disabled")
	}
	call(t, a, providers+id, "PUT", data{"is_enabled": true})
	if !strings.Contains(call(t, a, "/api/inference/chat/completions", "POST", input), "answer") {
		t.Fatal("stream")
	}
	task := taskPost(t, a, "", data{"title": "external", "prompt": "message", "model": model, "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}, "notify": "none"}, 201)
	if task["blockedReason"] != nil {
		t.Fatal(task)
	}
	tid := task["id"].(string)
	taskPost(t, a, "/"+tid+"/run", data{}, 202)
	result := awaitTask(t, a, tid)
	if result["model"] != model || calls.Load() != 1 || !strings.Contains(call(t, a, "/api/chat/threads/"+result["threadId"].(string)+"/messages", "GET", nil), "answer") {
		t.Fatal(result)
	}
	for _, path := range []string{"/redirect", "/denied"} {
		key, _ := a.EncryptCredential(secret)
		call(t, a, providers+id, "PUT", data{"base_url": endpoint.URL + path, "encrypted_api_key": key})
		if code, raw := requestLocal(a.State().Base, providers+"models", "POST", probe, false); code != 400 || strings.Contains(raw, secret) {
			t.Fatal("unexpected response")
		}
	}
	if parse(t, call(t, a, providers+id, "PUT", data{"clear_api_key": true}))["has_api_key"] != false {
		t.Fatal("clear")
	}
	call(t, a, providers+id, "DELETE", nil)
	if strings.Contains(call(t, a, providers, "GET", nil), id) {
		t.Fatal("not deleted")
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal("unexpected training worker")
	}
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			b, _ := os.ReadFile(path)
			if bytes.Contains(b, []byte(secret)) {
				t.Error("plaintext on disk")
			}
		}
		return err
	})
}
