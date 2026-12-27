//go:build darwin && arm64

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestTrainingBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" || os.Getenv("BQTRAIN_MLX_TEST") != "1" {
		t.Skip("opt-in browser and MLX module test")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", "scripts/tiny_model.py", filepath.Join(root, "tiny-llama"))
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	a := localApp(t, root, cfg)
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") == "1" {
		cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", "scripts/tiny_moe.py", "prepare", root)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
		a.local.native.AllowDatasetFile(filepath.Join(root, "calibration.jsonl"))
	}
	browserFixture(t, a, "training")
	if os.Getenv("BQTRAIN_COMPRESSION_TEST") == "1" {
		data, err := os.ReadFile(filepath.Join(root, "workspace", "exports", "compressed-int8", "config.json"))
		var config struct {
			Quant map[string]any `json:"quantization_config"`
		}
		if err != nil || json.Unmarshal(data, &config) != nil || config.Quant["quant_method"] != "torchao" {
			t.Fatal("missing compressed model metadata", err)
		}
	}
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") == "1" {
		cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", "scripts/tiny_moe.py", "verify", filepath.Join(root, "workspace", "exports", "moe-export"))
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	if matches, e := filepath.Glob(filepath.Join(root, "workspace", "exports", "*", "adapters.safetensors")); e != nil ||
		len(matches) != 1 {
		t.Fatal("missing export", matches, e)
	}
}

func TestMediaTrainingBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" || os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in browser and Diffusers module test")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", "scripts/tiny_sd.py", filepath.Join(root, "tiny-sd"))
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	a := localApp(t, root, cfg)
	browserFixture(t, a, "media-training")
	if matches, e := filepath.Glob(filepath.Join(root, "workspace", "outputs", "*", "pytorch_lora_weights.safetensors")); e != nil ||
		len(matches) != 1 {
		t.Fatal("missing image adapter", matches, e)
	}
}

func TestDecisionTrainingBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" || os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("opt-in Unsloth core and browser module test")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", "scripts/tiny_model.py", filepath.Join(root, "tiny-llama"))
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	a := localApp(t, root, cfg)
	browserFixture(t, a, "decision-training")
}
