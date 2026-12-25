//go:build !windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

// Runs a real Studio with its normal policy, approval and tool-loop code. Only
// replace the final executor, inside the disposable child, before signalling
// readiness. No generated code, filesystem action or real web request runs.
const fixtureStudio = `
import sys
from pathlib import Path
script = Path(sys.argv[-1])
source = script.read_text()
marker = '    print("BQTRAIN_PORT='
assert source.count(marker) == 1
hook = """
    from core.inference import studio_tool_loop as loop
    def safe_tool(name, arguments, output_callback=None, **kw):
        assert name in ('web_search','python') and not kw.get('disable_sandbox')
        if output_callback:
            output_callback("fixture-output")
        return "fixture-result-42"
    loop.execute_tool = safe_tool
"""
exec(compile(source.replace(marker, hook + marker), str(script), "exec"))
`

// An OpenAI fixture returns a tool request, then answers only after the tool
// response and matching call id have actually travelled back through Studio.
const fixtureLlama = `
import json,os,sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
def arg(k): return sys.argv[sys.argv.index(k)+1]
alias=arg("--alias")
class Handler(BaseHTTPRequestHandler):
    def log_message(self,*args): pass
    def do_GET(self):
        self.send_response(200)
        self.end_headers()
        self.wfile.write(json.dumps({"data":[{"id":alias}]}).encode())
    def do_POST(self):
        assert self.headers["Authorization"] == "Bearer "+os.environ["LLAMA_API_KEY"]
        req=json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        assert self.path == "/v1/chat/completions" and req["model"]==alias
        messages=req["messages"]
        last=messages[-1]
        tools=[f["function"]["name"] for f in req.get("tools") or []]
        if "force_failure" in str(last.get("content")):
            self.send_error(500)
            return
        self.send_response(200)
        self.send_header("Content-Type","text/event-stream")
        self.end_headers()
        def emit(delta,finish=None):
            chunk={"id":"cmpl-test","object":"chat.completion.chunk","created":1,"model":alias,
                   "choices":[{"index":0,"delta":delta,"finish_reason":finish}]}
            self.wfile.write(("data: "+json.dumps(chunk)+"\n\n").encode())
        emit({"role":"assistant"})
        if last["role"]=="tool":
            assert messages[-2]["tool_calls"][0]["id"]==last["tool_call_id"]
            emit({"content":"verified-final-42" if "fixture-result-42" in str(last) else "rejected-result"})
            emit({},"stop")
        elif tools:
            name="python" if "python" in tools else "web_search"
            args={"code":"# simulated only"} if name=="python" else {"query":"fixture"}
            emit({"tool_calls":[{"id":"test-call","type":"function","index":0,
                   "function":{"name":name,"arguments":json.dumps(args)}}]})
            emit({},"tool_calls")
        else:
            emit({"content":"plain-answer"})
            emit({},"stop")
        self.wfile.write(b'data: {"choices":[],"usage":{"prompt_tokens":6,"completion_tokens":8,"total_tokens":14}}\n\ndata: [DONE]\n\n')
ThreadingHTTPServer(("127.0.0.1",int(arg("--port"))),Handler).serve_forever()
`

func toolFixture(t *testing.T, dir string) (*App, string) {
	t.Helper()
	file := os.Getenv("BQ_NATIVE_FIXTURE")
	if os.Getenv("BQ_NATIVE_STUDIO") != "1" || file == "" {
		t.Skip("requires installed Studio and small GGUF fixture")
	}
	root := t.TempDir()
	python := studio.Interpreter(root, studio.Config{})
	if python == "" {
		t.Fatal("missing Studio Python")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("OLLAMA_MODELS", "")
	script := func(name, src string) string {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte("#!"+python+" -I\n"+src), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if dir == "" {
		script("llama-server", fixtureLlama)
		dir = root
	}
	cfg := studio.Config{Python: script("python-fixture", fixtureStudio), LlamaDir: dir, Tools: true}
	a := localApp(t, root, cfg)
	call(t, a, "/api/inference/load", "POST", data{"model_path": file, "max_seq_length": 8192})
	if a.State().PID != 0 {
		t.Fatal("Studio started during load")
	}
	return a, file
}

// The random tiny model tests the real OpenAI transport, not tool selection.
func TestToolTransport(t *testing.T) {
	dir := os.Getenv("BQ_NATIVE_ENGINE")
	if dir == "" {
		t.Skip("requires a real llama-server")
	}
	a, file := toolFixture(t, dir)
	if err := a.StartStudio(); err != nil {
		t.Fatal(err)
	}
	const path = "/api/inference/"
	status := func() any { return parse(t, call(t, a, path+"status", "GET", nil))["pid"] }
	pid := status()
	req := data{"model": file, "messages": []data{{"role": "user", "content": "apple"}}, "max_tokens": 8, "stream": true, "enable_tools": true, "enabled_tools": []string{"web_search"}, "permission_mode": "ask", "sandbox_level": "high", "max_tool_calls_per_message": 1, "tool_call_timeout": 10}
	stream := call(t, a, path+"chat/completions", "POST", req)
	if !strings.Contains(stream, "[DONE]") || !strings.Contains(stream, "choices") || strings.Contains(stream, `"error":`) || a.State().PID == 0 || pid == nil || status() != pid {
		t.Fatalf("tool transport failed %.1200s", stream)
	}
}

func TestNativeTools(t *testing.T) {
	a, file := toolFixture(t, "")
	if err := a.StartStudio(); err != nil {
		t.Fatal(err)
	}
	req := data{"model": file, "messages": []data{{"role": "user", "content": "test-query"}}, "stream": true, "thread_id": "thread", "session_id": "thread", "enable_tools": true, "enabled_tools": []string{"web_search"}, "permission_mode": "auto", "sandbox_level": "high", "max_tool_calls_per_message": 3, "tool_call_timeout": 10}
	const base = "/api/inference/"
	call(t, a, "/api/chat/threads", "POST", data{"id": "thread", "title": "test", "modelType": "base", "createdAt": 1})
	call(t, a, "/api/chat/threads/thread/messages/user", "PUT", data{"id": "user", "threadId": "thread", "role": "user", "content": []data{{"type": "text", "text": "test-query"}}, "createdAt": 1})
	start := func(id string) {
		call(t, a, base+"chat-runs", "POST", data{"threadId": "thread", "runId": id, "assistantMessageId": id, "userMessageId": "user", "requestPayload": req})
	}
	events := func(id string) string { return call(t, a, base+"chat-runs/"+id+"/events", "POST", data{}) }
	start("ok")
	res := events("ok")
	for _, field := range []string{"tool_start", "tool_end", "fixture-result-42", "verified-final-42", `"status":"completed"`} {
		if !strings.Contains(res, field) {
			t.Fatalf("missing %s %.2500s %v", field, res, a.Logs())
		}
	}
	saved := call(t, a, "/api/chat/threads/thread/messages/ok", "GET", nil)
	for _, field := range []string{"tool-call", "fixture-result-42", "verified-final-42"} {
		if !strings.Contains(saved, field) {
			t.Fatal(saved)
		}
	}
	req["stream"] = false
	if raw := call(t, a, base+"chat/completions", "POST", req); !json.Valid([]byte(raw)) || !strings.Contains(raw, "verified-final-42") {
		t.Fatalf("non-streaming web_search response %.600s", raw)
	}
	req["stream"] = true
	req["messages"] = []data{{"role": "user", "content": "force_failure"}}
	start("bad")
	if res := events("bad"); !strings.Contains(res, `"status":"failed"`) {
		t.Fatal(res)
	}
	req["messages"] = []data{{"role": "user", "content": "retry"}}
	start("retry")
	if res := events("retry"); !strings.Contains(res, "verified-final-42") {
		t.Fatal(res)
	}
}

func TestToolBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Playwright")
	}
	a, _ := toolFixture(t, "")
	call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"toolsEnabled": true, "codeToolsEnabled": true, "permissionMode": "ask", "maxTokens": 128}})
	if err := a.StartStudio(); err != nil {
		t.Fatal(err)
	}
	browserFixture(t, a, "tools")
}

func browserFixture(t *testing.T, a *App, mode string) {
	t.Helper()
	raw, _ := json.Marshal(a.State())
	timeout := 70 * time.Second
	if mode == "splash" {
		timeout = 4 * time.Minute
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/smoke_native.cjs", mode)
	cmd.Stdin = bytes.NewReader(raw)
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatal(e, string(out), a.Logs())
	}
	t.Log(string(out))
}
