package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattn/go-shellwords"
	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

func TestAgentProfiles(t *testing.T) {
	if len(Clients) != 10 {
		t.Fatal(len(Clients))
	}
	for _, c := range Clients {
		flag := Options{
			Agent:          c.Key,
			Model:          "owner/A 'test' model",
			APIKey:         "secret-fixture",
			Context:        4096,
			Output:         128,
			Engine:         "llama.cpp",
			Variant:        "Q4_K_M",
			TensorParallel: true,
			Reasoning:      "on",
			Effort:         "low",
			Persist:        true,
			Serve:          true,
			Passthrough:    []string{"resume", "a;$(id)", "", "--test"},
		}
		command, e := flag.Command("bqtraind")
		if e != nil || strings.Contains(command, flag.APIKey) {
			t.Fatal(e, command)
		}
		parser := shellwords.NewParser()
		parser.ParseEnv = false
		parser.ParseBacktick = false
		parts, e := parser.Parse(command)
		if e != nil || !slices.Equal(parts[1:], flag.Args()) {
			t.Fatal(parts, flag.Args(), e)
		}
		restored, e := Parse(parts[2:])
		if e != nil || !slices.Equal(flag.Args(), restored.Args()) {
			t.Fatal(restored, e)
		}
		p, e := flag.PreviewProfile()
		if e != nil || p.Program != c.Command || strings.Contains(renderJSON(p), flag.APIKey) {
			t.Fatal(e, p)
		}
		for name, body := range p.Files {
			var err error
			switch filepath.Ext(name) {
			case ".toml":
				var config object
				err = toml.Unmarshal([]byte(body), &config)
			case ".yaml":
				var config object
				err = yaml.Unmarshal([]byte(body), &config)
			default:
				if !json.Valid([]byte(body)) {
					t.Fatal(name)
				}
			}
			if err != nil {
				t.Fatal(c.Key, err)
			}
		}
		flag.Delegate = true
		delegated, e := flag.PreviewProfile()
		if (e == nil) != c.Delegate {
			t.Fatal(c.Key, e)
		}
		if c.Delegate &&
			(delegated.Environment["CODEX_HOME"] != "" || delegated.Environment["ANTHROPIC_MODEL"] != "" || len(delegated.Files) != 0) {
			t.Fatal("changed parent model")
		}
	}
	for _, args := range [][]string{{"unknown"}, {"pi", "--model"}, {"pi", "--context-length", "bogus"}, {"pi", "--model", "--check"}, {"claude", "--serve"}, {"pi", "--server", "http://example.org/v1"}, {"claude", "--model", "secret\nhelp"}, {"pi", "--model", "x", "--gguf-variant", "Q8"}} {
		if _, e := Parse(args); e == nil {
			t.Fatal("expected rejection", args)
		}
	}
	for _, shell := range []string{"powershell", "cmd", "posix"} {
		opt := Options{Agent: "pi", Shell: shell, Model: "local example"}
		if v, e := opt.Command("/folder with spaces/bqtraind"); e != nil || !strings.Contains(v, "local example") {
			t.Fatal(e, v)
		}
		if shell == "cmd" {
			opt.Model = "%TEMP%"
			if _, e := opt.Command("bqtraind"); e == nil {
				t.Fatal("cmd expansion")
			}
		}
	}
}

func TestAgentRelay(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer key-only-on-server" {
			t.Error("relay forwarded wrong token")
		}
		if r.Method == "GET" {
			reply(w, 200, object{"data": []object{
				{"id": "embed", "capabilities": object{"embeddings": true}},
				{"id": "hidden", "loaded": false},
				{"id": "current", "context_length": 4096},
			}})
			return
		}
		var data object
		_ = json.NewDecoder(r.Body).Decode(&data)
		if data["model"] != "current" || integer(data, "max_tokens") != 48 {
			t.Error("relay model or output cap")
		}
		calls.Add(1)
		if data["stream"] == true {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"fixture\"}}]}\n\ndata: [DONE]\n\n")
			return
		}
		reply(
			w,
			200,
			object{
				"choices": []object{{"message": object{"content": "fixture"}}},
				"usage":   object{"prompt_tokens": 3, "completion_tokens": 1},
			},
		)
	}))
	defer h.Close()
	opt := Options{Agent: "antigravity", Endpoint: h.URL, APIKey: "key-only-on-server", Output: 48}
	resolved, e := resolve(t.Context(), opt)
	if e != nil || resolved.Model != "current" || resolved.Context != 4096 {
		t.Fatal(e, resolved.Model)
	}
	addr, token, stop, e := startGateway(t.Context(), resolved, opt)
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	if token == opt.APIKey {
		t.Fatal("reused upstream key")
	}
	send := func(path, auth, origin string, m object, status int) string {
		req, _ := http.NewRequestWithContext(t.Context(), "POST", addr+path, strings.NewReader(renderJSON(m)))
		req.Header.Set("Authorization", "Bearer "+auth)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != status || strings.Contains(string(b), opt.APIKey) {
			t.Fatal(res.StatusCode, string(b))
		}
		return string(b)
	}
	send("/chat/completions", "wrong", "", object{}, 401)
	send("/chat/completions", token, "https://example.org", object{}, 401)
	send("/mcp", token, "", object{}, 404)
	if !strings.Contains(
		send("/chat/completions", token, "", object{"model": "other", "max_tokens": 200}, 200),
		"fixture",
	) {
		t.Fatal("no response")
	}
	contents := object{"contents": []object{{"role": "user", "parts": []object{{"text": "question"}}}}}
	for _, method := range []string{"generateContent", "streamGenerateContent"} {
		if text := send("/models/model:"+method, token, "", contents, 200); !strings.Contains(text, "fixture") ||
			!strings.Contains(text, "STOP") {
			t.Fatal(text)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	delegate := Target{Base: addr, Model: "current", Key: token}
	var in, out bytes.Buffer
	for i, method := range []string{"initialize", "tools/list", "tools/call", "tools/call"} {
		tool := "ask_local_model"
		if i == 2 {
			tool = "terminal"
		}
		_ = json.NewEncoder(&in).
			Encode(object{"id": i, "jsonrpc": "2.0", "method": method, "params": object{"name": tool, "arguments": object{"question": "hello"}}})
	}
	if e = serveDelegate(t.Context(), &in, &out, delegate); e != nil || calls.Load() != 4 ||
		!strings.Contains(out.String(), "fixture") ||
		!strings.Contains(out.String(), `"isError":true`) {
		t.Fatal(e, out.String())
	}
}

func TestAgentPreview(t *testing.T) {
	root := t.TempDir()
	var buf bytes.Buffer
	r := Runner{StateRoot: root, Out: &buf, Start: func(context.Context, Options) (Target, func(), error) {
		t.Fatal("preview started model")
		return Target{}, nil, nil
	}}
	if e := r.Run(t.Context(), []string{"pi", "--serve", "--model", "fixture", "--api-key", "secret-preview", "--no-launch"}); e != nil ||
		strings.Contains(buf.String(), "secret-preview") {
		t.Fatal(e, buf.String())
	}
	entries, _ := os.ReadDir(root)
	if len(entries) > 0 {
		t.Fatal("preview wrote files")
	}
	profile := Profile{Files: map[string]string{"User/chatLanguageModels.json": "fixture"}}
	cleanup, e := materialize(root, profile)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = materialize(root, profile); e == nil {
		t.Fatal("overwrote existing config")
	}
	name := filepath.Join(root, "User", "chatLanguageModels.json")
	if e = os.WriteFile(name, []byte("updated"), 0600); e != nil {
		t.Fatal(e)
	}
	cleanup()
	if b, _ := os.ReadFile(name); string(b) != "updated" {
		t.Fatal("removed user changes")
	}
}

// The fixture is this test executable in a private, otherwise empty PATH.
// No installed coding client, account, or project is launched by a test.
func TestMain(m *testing.M) {
	if os.Getenv("BQTRAIN_FAKE_PI_CLIENT") == "1" && os.Getenv(clientToken) != "" {
		home := os.Getenv("PI_CODING_AGENT_DIR")
		data, e := os.ReadFile(filepath.Join(home, "models.json"))
		if e != nil || !json.Valid(data) || os.Getenv("BQTRAIN_API_KEY") != "" ||
			os.Getenv(clientToken) == "upstream-secret" {
			os.Exit(2)
		}
		endpoint := os.Getenv(clientURL)
		req, _ := http.NewRequest("GET", endpoint+"/models", nil)
		req.Header.Set("Authorization", "Bearer "+os.Getenv(clientToken))
		res, e := http.DefaultClient.Do(req)
		if e != nil || res.StatusCode != 200 {
			os.Exit(3)
		}
		_ = res.Body.Close()
		_ = json.NewEncoder(os.Stdout).Encode(object{"args": os.Args[1:], "home": home, "url": endpoint})
		os.Exit(0)
	}
	os.Exit(m.Run())
}
func TestAgentProcess(t *testing.T) {
	root := t.TempDir()
	file, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	prog := "pi"
	if runtime.GOOS == "windows" {
		prog += ".exe"
	}
	if e = os.Link(file, filepath.Join(root, prog)); e != nil {
		data, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(root, prog), data, 0700); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("PATH", root)
	t.Setenv("BQTRAIN_FAKE_PI_CLIENT", "1")
	t.Setenv("BQTRAIN_API_KEY", "upstream-secret")
	var out bytes.Buffer
	stopped := false
	r := Runner{StateRoot: root, Out: &out, Err: &out, Start: func(context.Context, Options) (Target, func(), error) {
		return Target{
			Base:    "http://127.0.0.1:9999/v1",
			Key:     "upstream-secret",
			Model:   "fixture",
			Context: 4096,
		}, func() { stopped = true }, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	e = r.Run(ctx, []string{"pi", "--serve", "--model", "fixture", "--", "resume", "two words"})
	var result object
	if e != nil || !stopped || json.Unmarshal(out.Bytes(), &result) != nil ||
		!strings.Contains(out.String(), "two words") {
		t.Fatal(e, out.String())
	}
	if _, e = os.Stat(value(result, "home")); !os.IsNotExist(e) {
		t.Fatal("profile leaked")
	}
	if res, e := http.Get(value(result, "url") + "/models"); e == nil {
		res.Body.Close()
		t.Fatal("relay still open")
	}
}
