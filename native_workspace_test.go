package main

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func TestNativeOwnedWorkspace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, t.TempDir(), studio.Config{StudioInference: true})
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Error(w, "unexpected workspace proxy", 500)
	}))
	defer upstream.Close()
	c, e := studio.NewClient(upstream.URL)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	defer func() {
		a.mu.Lock()
		a.client = nil
		a.local.stopping = false
		a.state.StudioLogin, a.state.ManagedLogin = false, false
		a.mu.Unlock()
	}()
	for _, phase := range []string{"absent", "starting", "connected", "stopping"} {
		a.mu.Lock()
		if phase != "absent" {
			a.client = c
		}
		a.local.stopping = phase == "stopping"
		a.state.StudioLogin = phase == "starting"
		a.state.ManagedLogin = phase == "connected" || phase == "stopping"
		a.mu.Unlock()
		for _, p := range []string{"chat/projects", "chat/threads", "library", "hub/datasets/local", "hub/datasets/cached", "data-recipe/recipes", "data-recipe/models", "data-recipe/providers", "inference/media/catalog", "inference/media/providers", "inference/media/engines"} {
			if code, raw := requestLocal(a.State().Base, "/api/"+p, "GET", nil, true); code != 200 {
				t.Fatalf("%s %s %d %s", phase, p, code, raw)
			}
		}
		if code, _ := requestLocal(a.State().Base, "/api/data-recipe/not-a-route", "POST", data{}, true); code != 404 {
			t.Fatalf("%s unexpected fallback %d", phase, code)
		}
	}
	if hits.Load() != 0 {
		t.Fatalf("owner requests reached Studio %d times", hits.Load())
	}
}

func TestNativeRecipePipeline(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, root, studio.Config{})
	const prefix = "/api/data-recipe"
	recipe := data{"columns": []data{
		{"name": "n", "column_type": "sampler", "sampler_type": "uniform", "params": data{"low": 1, "high": 99, "decimal_places": 0}, "drop": true},
		{"name": "instruction", "column_type": "expression", "expr": "计算 {{ n | int }} + 1"},
		{"name": "output", "column_type": "expression", "expr": "{{ (n | int) + 1 }}"},
	}, "processors": []data{{"name": "chat", "processor_type": "schema_transform", "template": data{"messages": []data{{"role": "user", "content": "{{ instruction }}"}, {"role": "assistant", "content": "{{ output }}"}}}}}}
	payload := data{"recipe": recipe, "run": data{"rows": 25, "execution_type": "full", "run_name": "演示数据", "run_config": data{"buffer_size": 10}}}
	call(t, a, prefix+"/recipes/math", "PUT", data{"id": "math", "name": "口算", "payload": payload, "createdAt": 1, "updatedAt": 1})
	if result := parse(t, call(t, a, prefix+"/validate", "POST", payload)); result["valid"] != true {
		t.Fatal(result)
	}
	payload["recipe_id"] = "math"
	start := parse(t, call(t, a, prefix+"/jobs", "POST", payload))
	if start["native"] != true {
		t.Fatal(start)
	}
	id := start["job_id"].(string)
	job := prefix + "/jobs/" + id
	events := call(t, a, job+"/events?after=1", "POST", data{})
	if !strings.Contains(events, "数据集已生成") || strings.Contains(events, "已创建配方任务") {
		t.Fatal(events)
	}
	status := parse(t, call(t, a, job+"/status", "GET", nil))
	if status["status"] != "completed" || status["dataset_rows"] != float64(25) || status["bqNative"] != true {
		t.Fatal(status)
	}
	path := status["artifact_path"].(string)
	if path != filepath.Join(root, "studio", "assets", "datasets", "recipes", "recipe_bq_"+id) {
		t.Fatal(path)
	}
	page := parse(t, call(t, a, job+"/dataset?limit=20&offset=20", "GET", nil))
	if page["total"] != float64(25) || len(page["dataset"].([]any)) != 5 {
		t.Fatal(page)
	}
	output := page["dataset"].([]any)[0].(data)
	if len(output) != 2 || output["n"] != nil {
		t.Fatal(output)
	}
	if got := call(t, a, job+"/dataset?processor=chat&limit=1", "GET", nil); !strings.Contains(got, "messages") {
		t.Fatal(got)
	}
	if got := call(t, a, "/api/hub/datasets/local", "GET", nil); !strings.Contains(got, "演示数据") || !strings.Contains(got, "parquet-files") {
		t.Fatal(got)
	}
	fmt := parse(t, call(t, a, "/api/hub/datasets/check-format", "POST", data{"dataset_name": filepath.Join(path, "parquet-files")}))
	if fmt["total_rows"] != float64(25) || len(fmt["preview_samples"].([]any)) == 0 {
		t.Fatal(fmt)
	}
	download := func(format string) []byte {
		t.Helper()
		v := parse(t, call(t, a, job+"/download-url?format="+format+"&artifact_path="+url.QueryEscape(path)+"&filename=口算", "GET", nil))
		link := prefix + v["path"].(string)
		ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
		defer stop()
		res, err := a.gate.Download(ctx, link, "")
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		content, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != 200 {
			t.Fatal(res.StatusCode, err, string(content))
		}
		if code, _ := requestLocal(a.State().Base, link, "GET", nil, false); code != 403 {
			t.Fatal("replayed download", code)
		}
		return content
	}
	if e := os.WriteFile(filepath.Join(path, "private.txt"), []byte("unrelated"), 0600); e != nil {
		t.Fatal(e)
	}
	raw := download("parquet")
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil || len(z.File) != 7 {
		t.Fatal(e, z)
	}
	for _, f := range z.File {
		if !strings.HasSuffix(f.Name, ".parquet") && f.Name != "metadata.json" {
			t.Fatal("unexpected export", f.Name)
		}
	}
	if code, _ := requestLocal(a.State().Base, job+"/download-url?format=jsonl&artifact_path="+url.QueryEscape(root), "GET", nil, false); code == 200 {
		t.Fatal("unrelated directory")
	}
	if a.State().PID != 0 || a.State().Python != "" {
		t.Fatal("unexpected Studio")
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	a = localApp(t, root, studio.Config{})
	history := call(t, a, prefix+"/recipes/math/executions", "GET", nil)
	if !strings.Contains(history, id) || !strings.Contains(history, "completed") || strings.Contains(history, "计算 ") {
		t.Fatal(history)
	}
	if got := call(t, a, job+"/dataset?limit=1", "GET", nil); !strings.Contains(got, "instruction") {
		t.Fatal(got)
	}
	jsonl := bytes.Split(bytes.TrimSpace(download("jsonl")), []byte("\n"))
	if len(jsonl) != 25 {
		t.Fatal(len(jsonl))
	}
	for _, line := range jsonl {
		if !json.Valid(line) {
			t.Fatalf("bad JSONL %s", line)
		}
	}
}

// This scenario uses the built Vue bundle and the authenticated desktop
// gateway. Only native dialogs and the external text model are fixtures.
func TestSidebarBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright and a built frontend")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	browserFixture(t, localApp(t, t.TempDir(), studio.Config{}), "sidebar")
}

func TestNativeWorkspaceBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright and a built frontend")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	endpoint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_ = json.NewEncoder(w).Encode(data{"data": []data{{"id": "shell-test"}}})
			return
		}
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
			t.Error("unexpected model request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req data
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req["model"] != "shell-test" {
			t.Error("invalid text model request", err)
		}
		messages, _ := json.Marshal(req["messages"])
		text := "测试答案"
		switch {
		case bytes.Contains(messages, []byte("评分标准")):
			text = `{"quality":{"score":"3","reasoning":"示例"}}`
		case bytes.Contains(messages, []byte("概括以下文档")):
			text = `{"summary":"摘要内容"}`
		case bytes.Contains(messages, []byte("编写可运行")):
			text = "def answer():\n    return 4\n"
		case bytes.Contains(messages, []byte("提出一个")):
			text = "示例问题"
		}
		_ = json.NewEncoder(w).Encode(data{"choices": []data{{"message": data{"content": text}}}, "usage": data{"prompt_tokens": 4, "completion_tokens": 2}})
	}))
	defer endpoint.Close()
	a := localApp(t, t.TempDir(), studio.Config{StudioInference: true})
	call(t, a, "/api/providers/", "POST", data{"provider_type": "custom", "display_name": "测试回环", "base_url": endpoint.URL + "/v1", "models": []string{"shell-test"}})
	browserFixture(t, a, "workspace")
	if a.State().PID != 0 || a.State().StudioLogin {
		t.Fatal("unexpected Studio process or login")
	}
}
