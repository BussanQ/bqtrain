package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"bqtrain/internal/hostenv"
)

// The merge worker and quantizer can require different Transformers versions.
func TestCompressionExport(t *testing.T) {
	if os.Getenv("BQTRAIN_COMPRESSION_TEST") != "1" {
		t.Skip("opt-in offline model compression")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	quant := os.Getenv("BQTRAIN_COMPRESSION_PYTHON")
	if quant == "" {
		quant = cfg.Python
	}
	script := func(py string, args ...string) {
		t.Helper()
		options := []string{"-IB", join("..", "..", "scripts", "tiny_compression.py")}
		cmd := exec.CommandContext(t.Context(), py, append(options, args...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
	}
	script(cfg.Python, "prepare", root)
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	available := agentAPI(t, s, "GET", "export/llm-compressor-probe", nil, 200)
	methods := []string{"torchao_fp8", "torchao_int8", "w8a8", "fp8", "w4a16", "mxfp4", "mxfp8", "fp8_static", "nvfp4"}
	file := join(root, "calibration.jsonl")
	s.AllowDatasetFile(file)
	var items []M
	for _, method := range methods {
		if !slices.Contains(list(available["methods"]), any(method)) {
			t.Fatalf("missing %s: %v", method, available)
		}
		item := M{"compressed_method": method, "save_directory": method}
		if method == "fp8_static" || method == "nvfp4" {
			item["calibration_dataset"] = file
			item["num_calibration_samples"] = 8
		}
		items = append(items, item)
	}
	out := agentAPI(
		t,
		s,
		"POST",
		"export/run",
		M{"load": M{"checkpoint_path": join(root, "base"), "max_seq_length": 128}, "merged": items},
		200,
	)
	if out["phase"] != "success" || num(out, "steps_done") != len(methods) {
		t.Fatal(out)
	}
	if leftovers, _ := filepath.Glob(join(root, ".merged-*")); len(leftovers) != 0 {
		t.Fatal(leftovers)
	}
	script(quant, append([]string{"verify", s.workspaceLocation("exports")}, methods...)...)
	t.Log("已验证压缩模型", methods)
}
