package isolate

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMXCPlans(t *testing.T) {
	raw, e := mxcRequest(
		"123",
		`C:\work`,
		`cmd.exe /d /c echo checked`,
		[]string{`TEMP=C:\work`},
		[]string{`C:\Windows`},
		Default(),
	)
	if e != nil {
		t.Fatal(e)
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatal("invalid request")
	}
	for _, required := range []string{`"allowDaclMutation":false`, `"readwritePaths":["C:\\work"]`, `"egress":{"default":"deny"}`, `"hostLoopback":"deny"`, `"injection":false`, `"inheritDefaultEnv":false`} {
		if !strings.Contains(string(raw), required) {
			t.Fatal(string(raw))
		}
	}
	if path := os.Getenv("BQTRAIN_MXC_SCHEMA"); path != "" {
		// The official schema uses ECMAScript lookahead, which Go's RE2
		// deliberately lacks. Opt-in validation uses a full Draft 7 checker.
		cmd := exec.Command(
			"python3",
			"-I",
			"-c",
			`import json,sys,jsonschema;jsonschema.validate(json.load(sys.stdin),json.load(open(sys.argv[1], encoding='utf-8')))`,
			path,
		)
		cmd.Stdin = bytes.NewReader(raw)
		if report, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(e, string(report))
		}
	}
	if _, _, e = unpackExecutor([]byte("bad"), "amd64"); e == nil {
		t.Fatal("corrupt installer accepted")
	}
	if path := os.Getenv("BQTRAIN_MXC_PACKAGE"); path != "" {
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		for _, arch := range []string{"amd64", "arm64"} {
			exe, lic, e := unpackExecutor(raw, arch)
			if e != nil || len(exe) < 1<<20 || !bytes.Contains(lic, []byte("Microsoft")) {
				t.Fatal(e)
			}
		}
	}
}
func TestSandboxLimits(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS")
	}
	root := t.TempDir()
	dir := filepath.Join(root, "work")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	opts := Default()
	opts.FileMiB = 1
	p := Program{
		Root:      root,
		Directory: dir,
		Tool:      "python",
		Content:   `open('large','wb').write(b'x'*3000000)`,
		Options:   opts,
	}
	var buf bytes.Buffer
	if e := Run(t.Context(), p, &buf); e == nil {
		t.Fatal("file quota ignored")
	}
	st, e := os.Stat(filepath.Join(dir, "large"))
	if e != nil || st.Size() > 1<<20 {
		t.Fatal(st, e, buf.String())
	}
	p.Tool, p.Content = "terminal", "sleep 10"
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	if e = Run(ctx, p, &buf); e == nil || time.Since(start) > 5*time.Second {
		t.Fatal(e)
	}
	for _, tool := range []string{"terminal", "python"} {
		if v := ProbeTool(t.Context(), root, tool, opts); !v.Available {
			t.Fatal(v)
		}
	}
}
