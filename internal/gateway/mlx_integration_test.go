//go:build darwin && arm64

package gateway

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

// An opt-in exercise of the complete MLX path. The tiny model, synthetic
// dataset and exported adapter all live in a new, short-lived workspace.
func TestMLXWorkflow(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" {
		t.Skip("set BQTRAIN_MLX_TEST=1 with the Studio MLX environment installed")
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(cwd, "bq-mlx-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	cfg := studio.Config{}
	py := studio.Interpreter(root, cfg)
	if py == "" {
		t.Fatal("no Studio interpreter found")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	proc, pwd, err := studio.Launch(root, cfg, func(s string) {
		if strings.Contains(s, "Traceback") || strings.Contains(s, "Error:") {
			t.Log(s)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proc.Stop()
	origin, err := proc.WaitReady(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client, err := studio.NewClient(origin)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Login(ctx, "unsloth", pwd); err != nil {
		t.Fatal(err)
	}
	g, err := Open(client)
	if err != nil {
		t.Fatal(err)
	}
	defer g.Close()
	script := filepath.Join(cwd, "..", "..", "scripts")
	for _, args := range [][]string{
		{"-I", "-B", filepath.Join(script, "tiny_model.py"), filepath.Join(root, "tiny-llama")},
		{"-I", "-B", filepath.Join(script, "smoke_mlx.py")},
	} {
		cmd := exec.CommandContext(ctx, py, args...)
		cmd.Dir = root
		cmd.Stdin = strings.NewReader(g.Base + "\n")
		output, err := cmd.CombinedOutput()
		safe := strings.ReplaceAll(string(output), g.Base, "<local service>")
		if err != nil {
			t.Fatal(fmt.Errorf("%w: %s", err, safe))
		}
		t.Log(strings.TrimSpace(safe))
	}
}
