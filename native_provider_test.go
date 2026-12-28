//go:build !windows

package main

import (
	"bytes"
	"context"
	"database/sql"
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

func mustPreviewJSON(text string) []byte {
	b, _ := json.Marshal(data{"choices": []data{{"delta": data{"content": text}, "finish_reason": "stop"}}})
	return b
}
func TestProviderBrowser(t *testing.T)     { providerFixture(t, "providers") }
func TestConversationBrowser(t *testing.T) { providerFixture(t, "conversation") }
func providerFixture(t *testing.T, mode string) {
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
			raw := fmt.Sprint(m["messages"])
			answer := "ok"
			if strings.Contains(raw, "BANANA") && strings.Contains(raw, "ORANGE") {
				answer = `["香蕉","橙子"]`
			}
			if strings.Contains(raw, "创建一个可复用的助手") {
				answer = `{"name":"草稿助手","description":"处理记录","emoji":"A","starters":["查看记录"]}`
			}
			if strings.Contains(raw, "please rewrite this draft") {
				answer = "draft-improved"
			}
			if strings.Contains(raw, "续写最后一条助手回复") {
				answer = " continued"
			}
			fmt.Fprintf(w, `{"choices":[{"message":{"content":%q}}]}`, answer)
			return
		}
		messages := m["messages"].([]any)
		last := messages[len(messages)-1].(data)
		if last["content"] == "@dataset-review" {
			if m["skill_selection"] != nil || !strings.Contains(fmt.Sprint(messages[0]), "标签分布") {
				t.Error("未收到选中的技能或包含本机字段")
			}
			fmt.Fprint(w, "data: "+string(mustPreviewJSON("skill-delivered"))+"\n\ndata: [DONE]\n\n")
			return
		}
		if last["content"] == "fold sample" {
			fmt.Fprint(
				w,
				"data: "+string(
					mustPreviewJSON(
						"```html\n<h1>local-only</h1>\n```\n\n[fixture link](https://fixture.invalid/readme.txt?part=1)",
					),
				)+"\n\ndata: [DONE]\n\n",
			)
			return
		}
		if last["content"] == "preview fixture" {
			fmt.Fprint(
				w,
				"data: "+string(
					mustPreviewJSON("```tsx\nexport default function App(){return <h1>BQ preview</h1>}\n```"),
				)+"\n\ndata: [DONE]\n\n",
			)
			return
		}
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
		fmt.Fprintf(
			w,
			"data: {\"choices\":[{\"delta\":{\"content\":\"%s-answer\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n",
			m["model"],
		)
	}))
	defer endpoint.Close()
	root := t.TempDir()
	a := localApp(t, root, hostenv.Config{})
	if a.State().Python != "" {
		t.Fatal("found Python")
	}
	raw, _ := json.Marshal(a.State())
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "scripts/smoke_native.cjs", mode)
	cmd.Env = append(env, "BQ_TEST_ENDPOINT="+endpoint.URL+"/v1")
	if mode == "conversation" {
		dropped := filepath.Join(t.TempDir(), "drop-q4.gguf")
		head := make([]byte, 24)
		copy(head, "GGUF")
		head[4], head[8] = 3, 1
		if err := os.WriteFile(dropped, head, 0600); err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(cmd.Env, "BQ_TEST_DROP="+dropped)
	}
	cmd.Stdin = bytes.NewReader(raw)
	out, e := cmd.CombinedOutput()
	t.Log(strings.ReplaceAll(string(out), a.State().Base, "<gateway>"))
	if e != nil || a.State().PID != 0 {
		t.Fatal(e)
	}
	db, err := sql.Open("sqlite3", filepath.Join(root, "workspace", "bqtrain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if mode == "conversation" {
		var left int
		if e := db.QueryRow("SELECT (SELECT COUNT(*) FROM chat_threads)+(SELECT COUNT(*) FROM chat_messages)").Scan(&left); e != nil ||
			left != 0 {
			t.Fatal(e, left)
		}
		return
	}
	var total, temp int
	if err := db.QueryRow("SELECT COUNT(*), SUM(content_json LIKE '%temporary unrecorded fixture%') FROM chat_messages").Scan(&total, &temp); err != nil ||
		total < 4 ||
		temp != 0 {
		t.Fatal("临时对话写入历史", total, temp, err)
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
			fmt.Fprint(
				w,
				`{"data":[{"id":"chat","magpie_label":"Chat","modalities":{"input":["image","video"],"output":["text"]}}]}`,
			)
		case "/mcp/magpie/image":
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[
				{"name":"generate_image","inputSchema":{"properties":{"model":{"enum":["demo/paint","demo/draw"]}}}},
				{"name":"generate_video","inputSchema":{"properties":{"model":{"enum":["demo/movie"]}}}}
			]}}`)
		case "/v1/responses":
			var m data
			if json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != "chat" ||
				!strings.Contains(fmt.Sprint(m["input"]), "fixture") {
				t.Error("wrong prompt preview", m)
			}
			fmt.Fprint(
				w,
				`{"status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"enhanced preview fixture"}]}]}`,
			)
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
	cfg := hostenv.Config{}
	if os.Getenv("BQTRAIN_AUDIO_ASSETS_TEST") == "1" {
		dir := os.Getenv("BQTRAIN_TEST_MODEL_CACHE")
		if !filepath.IsAbs(dir) || !filepath.IsAbs(os.Getenv("BQTRAIN_MEDIA_BIN")) {
			t.Fatal("missing isolated audio fixture cache")
		}
		cfg.CacheDir = dir
	}
	a := localApp(t, t.TempDir(), cfg)
	call(
		t,
		a,
		"/api/providers/",
		"POST",
		data{
			"provider_type": "custom",
			"api_type":      "responses",
			"base_url":      endpoint.URL + "/v1",
			"display_name":  "magpie",
			"models":        []string{"chat"},
		},
	)
	browserFixture(t, a, "media-provider")
}

func TestNativeProviderLifecycle(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	t.Setenv("PATH", t.TempDir())
	root := t.TempDir()
	const secret = "synthetic-token-only"
	var calls atomic.Int32
	trap := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("credential crossed endpoint") }),
	)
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
	body := data{
		"display_name":      "mock",
		"base_url":          endpoint.URL + "/v1",
		"provider_type":     "custom",
		"encrypted_api_key": envelope,
		"extra_headers":     data{"X-Fixture": "yes"},
		"manual_models":     []string{"fixture/model:one"},
	}
	p := parse(t, call(t, a, providers, "POST", body))
	id := p["id"].(string)
	if p["has_api_key"] != true || p["native"] != true {
		t.Fatal(p)
	}
	for _, path := range []string{"", id} {
		if raw := call(t, a, providers+path, "GET", nil); strings.Contains(raw, secret) ||
			strings.Contains(raw, envelope) {
			t.Fatal("secret in response")
		}
	}
	if e = a.Stop(); e != nil {
		t.Fatal(e)
	}
	a = localApp(t, root, hostenv.Config{})
	if a.State().Python != "" {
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
		if status, raw := requestLocal(a.State().Base, providers+tc.path, tc.method, tc.input, true); status != 400 ||
			strings.Contains(raw, secret) {
			t.Fatal(tc.path, status)
		}
	}
	model := "external::" + id + "::fixture%2Fmodel%3Aone"
	input := data{
		"provider_id":    id,
		"external_model": "fixture/model:one",
		"messages":       []data{{"role": "user", "content": "Hi"}},
		"stream":         true,
	}
	call(t, a, providers+id, "PUT", data{"is_enabled": false})
	if code, _ := requestLocal(a.State().Base, "/api/inference/chat/completions", "POST", input, false); code != 400 {
		t.Fatal("disabled")
	}
	call(t, a, providers+id, "PUT", data{"is_enabled": true})
	if !strings.Contains(call(t, a, "/api/inference/chat/completions", "POST", input), "answer") {
		t.Fatal("stream")
	}
	task := taskPost(
		t,
		a,
		"",
		data{
			"title":    "external",
			"prompt":   "message",
			"model":    model,
			"timezone": "UTC",
			"schedule": data{"kind": "hourly", "hours": 1},
			"notify":   "none",
		},
		201,
	)
	if task["blockedReason"] != nil {
		t.Fatal(task)
	}
	tid := task["id"].(string)
	taskPost(t, a, "/"+tid+"/run", data{}, 202)
	result := awaitTask(t, a, tid)
	if result["model"] != model || calls.Load() != 1 ||
		!strings.Contains(
			call(t, a, "/api/chat/threads/"+result["threadId"].(string)+"/messages", "GET", nil),
			"answer",
		) {
		t.Fatal(result)
	}
	for _, path := range []string{"/redirect", "/denied"} {
		key, _ := a.EncryptCredential(secret)
		call(t, a, providers+id, "PUT", data{"base_url": endpoint.URL + path, "encrypted_api_key": key})
		if code, raw := requestLocal(a.State().Base, providers+"models", "POST", probe, false); code != 400 ||
			strings.Contains(raw, secret) {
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

func TestRemovedSettingsRoute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, t.TempDir(), hostenv.Config{})
	for _, method := range []string{"GET", "PUT", "POST", "DELETE"} {
		status, _ := requestLocal(a.State().Base, "/api/settings/developer", method, data{"confirmed": true}, false)
		if status != http.StatusNotFound {
			t.Fatal(method, status)
		}
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal("unexpected worker", a.Logs())
	}
}

func TestProviderAccountsBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HF_HUB_CACHE", "")
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != "GET" {
			t.Error("unexpected provider endpoint")
			http.NotFound(w, r)
			return
		}
		fmt.Fprint(
			w,
			`{"data":[{"id":"fixture","name":"Fixture display","context_length":16384,"supported_parameters":["tools","reasoning"],"pricing":{"prompt":"0.0000012","completion":"0.000003"}}]}`,
		)
	}))
	defer endpoint.Close()
	t.Setenv("BQ_TEST_ENDPOINT", endpoint.URL+"/v1")
	bin := t.TempDir()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(node, filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(bin, "claude"), []byte(`#!/bin/sh
[ "$3" = auth ] && [ "$4" = status ] || exit 2
echo '{"loggedIn":true,"authMethod":"claude.ai","email":"private@example.org"}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("BQTRAIN_CLAUDE_CODE", "")
	t.Setenv("BQTRAIN_PYTHON", "")
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{Tools: true}), "provider-accounts")
}
