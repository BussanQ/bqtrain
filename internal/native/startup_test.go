package native

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestStartupCompute(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	t.Setenv("BQTRAIN_DISABLE_WARMUP", "")
	t.Setenv("BQTRAIN_DISABLE_HELPER", "1")
	s := testService(t)
	const endpoint = "settings/startup-compute"
	if len(warmSelection(M{})) > 0 {
		t.Fatal("must default off")
	}
	expected := []string{"hardware", "media", "quantization"}
	if !slices.Equal(warmSelection(M{"quantization": true}), expected) {
		t.Fatal("missing shared dependencies")
	}
	if !slices.Equal(warmSelection(M{"text": true, "datasets": true}), []string{"hardware", "text", "datasets"}) {
		t.Fatal("text dependencies")
	}
	agentAPI(t, s, "PUT", endpoint, M{"hardware": "yes"}, 400)
	agentAPI(t, s, "PUT", endpoint, M{"helper": true}, 400)
	agentAPI(t, s, "PUT", endpoint, M{"quantization": true}, 200)
	get := func() M { return agentAPI(t, s, "GET", endpoint, nil, 200) }
	if get()["running"] != false || get()["helper_disabled"] != true {
		t.Fatal("settings should not execute")
	}
	t.Setenv("BQTRAIN_DISABLE_WARMUP", "1")
	agentAPI(t, s, "POST", endpoint, M{"action": "prepare"}, 400)
	if runtime.GOOS == "windows" {
		return
	}
	t.Setenv("BQTRAIN_DISABLE_WARMUP", "")
	// Simulate the offline import-check protocol. No ML runtime is imported.
	py := join(t.TempDir(), "fake-python")
	if e := os.WriteFile(py, []byte(`#!/bin/sh
test "$HF_HUB_OFFLINE" = 1 && test "$TRANSFORMERS_OFFLINE" = 1 || exit 3
read -r modules || :
test "$modules" = '["hardware","media","quantization"]' || exit 4
printf 'noise\nBQ_WARM\t["hardware","ready"]\nBQ_WARM\t["helper","ready"]\nBQ_WARM\t["media","ready"]\nBQ_WARM\t["quantization","missing"]\n'
`), 0700); e != nil {
		t.Fatal(e)
	}
	s.training.python.Store(&py)
	agentAPI(t, s, "POST", endpoint, M{"action": "prepare"}, 200)
	deadline := time.Now().Add(3 * time.Second)
	for get()["running"] == true {
		if time.Now().After(deadline) {
			t.Fatal("startup still running")
		}
		time.Sleep(time.Millisecond)
	}
	status := obj(get()["status"])
	if status["hardware"] != "ready" || status["media"] != "ready" || status["quantization"] != "missing" ||
		status["helper"] != nil {
		t.Fatal(status)
	}
}
func TestHelperModelBoundary(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	t.Setenv("BQTRAIN_DISABLE_HELPER", "")
	rev := strings.Repeat("a", 40)
	good := manifest{SHA: rev, Siblings: []file{{Name: helperFilename, Size: 397 << 20}}}
	if v, e := helperRevision(good); e != nil || v != rev {
		t.Fatal(v, e)
	}
	for _, bad := range []manifest{{SHA: rev, Siblings: []file{{Name: helperFilename, Size: 1 << 30}}}, {SHA: "current", Siblings: good.Siblings}, {SHA: rev, Siblings: []file{{Name: "other-Q4_K_M.gguf", Size: 1000}}}} {
		if _, e := helperRevision(bad); e == nil {
			t.Fatal("mutable or unexpected model accepted")
		}
	}
	s := testService(t)
	req := httptest.NewRequest("POST", "/", nil)
	if _, e := s.helperCompletion(context.WithValue(req.Context(), limitedRemoteKey{}, true), M{}, true); e != noAccess {
		t.Fatal("remote permission")
	}
	if runtime.GOOS == "windows" {
		return
	}
	python, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("fixture requires Python standard library")
	}
	dir := t.TempDir()
	s.cfg.LlamaDir = dir
	// Only standard-library HTTP. The subprocess verifies it never receives
	// paths, tool settings or a request to use an accelerator from a client.
	code := `import os,sys,json,http.server
def arg(k):return sys.argv[sys.argv.index(k)+1]
assert arg('--device')=='none' and arg('--n-gpu-layers')=='0'
assert '--slot-save-path' not in sys.argv
class Handler(http.server.BaseHTTPRequestHandler):
 def send(self,data):
  assert self.headers.get('authorization')=='Bearer '+os.environ['LLAMA_API_KEY']
  self.send_response(200);self.end_headers();self.wfile.write(json.dumps(data).encode())
 def do_GET(self):
  self.send({'id':arg('--alias')})
 def do_POST(self):
  req=json.loads(self.rfile.read(int(self.headers['content-length'])))
  assert req['model']==arg('--alias') and not req.get('tools') and not req['stream']
  self.send({'choices':[{'message':{'content':'{"a":"user","b":"assistant","unknown":"bad"}'}}]})
http.server.HTTPServer(('127.0.0.1',int(arg('--port'))),Handler).serve_forever()
`
	if e = os.WriteFile(join(dir, "fake.py"), []byte(code), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(join(dir, "llama-server"), []byte("#!/bin/sh\nexec \""+python+"\" -IB fake.py \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	root := join(s.cache(), "models--"+strings.ReplaceAll(helperModel, "/", "--"))
	for _, p := range []string{"refs", "snapshots/" + rev} {
		if e = os.MkdirAll(join(root, p), 0700); e != nil {
			t.Fatal(e)
		}
	}
	if e = os.WriteFile(join(root, "refs/main"), []byte(rev), 0600); e != nil {
		t.Fatal(e)
	}
	header := make([]byte, 24)
	copy(header, "GGUF")
	header[4], header[8] = 3, 1
	if e = os.WriteFile(join(root, "snapshots", rev, helperFilename), header, 0600); e != nil {
		t.Fatal(e)
	}
	if s.helperFile() == "" {
		t.Fatal("cache not found")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	v, e := s.assistDatasetMapping(ctx, M{"columns": []any{"a", "b"}, "samples": []any{M{"a": "q", "b": "a"}}})
	mapping, _ := v["suggested_mapping"].(map[string]string)
	if e != nil || v["success"] != true || mapping["a"] != "user" || len(mapping) != 2 ||
		!strings.Contains(str(v, "user_notification"), "辅助模型") {
		t.Fatal(v, e)
	}
	if n, loading := s.ModelState(); n != 0 || loading || s.helperPath != "" {
		t.Fatal("helper exposed")
	}
}
