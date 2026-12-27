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

	"bqtrain/internal/hostenv"
)

// Downloads the official per-platform engine to a disposable root. The Go worker
// exports F16 and Q8_0 fixtures before the local engine is loaded.
func TestGGUFWorkflow(t *testing.T) {
	if os.Getenv("BQTRAIN_GGUF_TEST") != "1" {
		t.Skip("requires network and training Python")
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
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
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
	cfg, err = hostenv.Load(root)
	if err != nil || cfg.Python != s.Python {
		t.Fatal("configuration not saved")
	}
	cmd := exec.CommandContext(ctx, s.Python, "-I", "-B", filepath.Join(cwd, "scripts", "smoke_gguf.py"))
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(s.Base + "\n")
	out, err := cmd.CombinedOutput()
	safe := strings.ReplaceAll(string(out), s.Base, "<local service>")
	if err != nil {
		t.Fatalf("%s: %s", err, safe)
	}
	t.Log(strings.TrimSpace(safe))
	if a.State().PID != 0 {
		t.Fatal("unexpected training worker after export")
	}
	if err = a.Stop(); err != nil || a.State().Phase != "stopped" {
		t.Fatal("service did not stop", err)
	}
}
