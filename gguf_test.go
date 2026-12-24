//go:build darwin && arm64

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

// Downloads the official per-platform engine to a disposable root. Python only builds
// the synthetic test fixture. The gateway and llama-server run without Studio.
func TestGGUFWorkflow(t *testing.T) {
	if os.Getenv("BQTRAIN_GGUF_TEST") != "1" {
		t.Skip("requires network and Studio Python")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(cwd, "bq-gguf-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	a := newApp(root)
	a.ctx = ctx
	cfg := studio.Config{Python: studio.Interpreter(root, studio.Config{})}
	if cfg.Python == "" {
		t.Fatal("no Studio interpreter found")
	}
	converter := a.State().LlamaDir
	if err = a.Install("llama", cfg); err != nil {
		t.Fatal(err)
	}
	defer a.Stop()
	for {
		s := a.State()
		if s.Phase == "running" {
			break
		}
		if s.Phase != "installing" && s.Phase != "starting" {
			t.Fatalf("unexpected phase %q: %s\n%s", s.Phase, s.Error, strings.Join(a.Logs(), "\n"))
		}
		select {
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	s := a.State()
	if s.LlamaSource != "private" || s.CanInstallLlama || s.LlamaDir != filepath.Join(root, "llama.cpp") {
		t.Fatal("new engine not selected")
	}
	cfg, err = studio.Load(root)
	if err != nil || cfg.Python != s.Python || cfg.Remote != "" {
		t.Fatal("configuration not saved")
	}
	cmd := exec.CommandContext(ctx, s.Python, "-I", "-B", filepath.Join(cwd, "scripts", "smoke_gguf.py"))
	cmd.Dir = root
	// Official runtime archives omit the Python converter.
	if env := os.Getenv("BQTRAIN_TEST_CONVERTER"); env != "" {
		converter = filepath.Dir(env)
	}
	cmd.Env = append(os.Environ(), "BQTRAIN_TEST_CONVERTER="+filepath.Join(converter, "convert_hf_to_gguf.py"))
	cmd.Stdin = strings.NewReader(s.Base + "\n")
	out, err := cmd.CombinedOutput()
	safe := strings.ReplaceAll(string(out), s.Base, "<local service>")
	if err != nil {
		t.Fatalf("%s: %s", err, safe)
	}
	t.Log(strings.TrimSpace(safe))
	if a.State().PID != 0 || a.State().Origin != "" {
		t.Fatal("GGUF launched Studio")
	}
	if err = a.Stop(); err != nil || a.State().Phase != "stopped" {
		t.Fatal("service did not stop", err)
	}
}
