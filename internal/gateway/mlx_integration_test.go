//go:build darwin && arm64

package gateway

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

// An opt-in exercise of the complete MLX path. The tiny model, synthetic
// dataset and exported adapter all live in a new, short-lived workspace.
func TestMLXWorkflow(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" {
		t.Skip("set BQTRAIN_MLX_TEST=1 with the MLX environment installed")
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
	cfg := hostenv.Config{}
	py := hostenv.Interpreter(root, cfg)
	if py == "" {
		t.Fatal("no interpreter found")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	svc, err := native.New(ctx, root, cfg, func(line string) { t.Log(line) })
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	g, err := OpenLocal(func(w http.ResponseWriter, r *http.Request) {
		if !svc.Handle(w, r) {
			http.NotFound(w, r)
		}
	})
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
