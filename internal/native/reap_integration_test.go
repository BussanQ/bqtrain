package native

import (
	"bytes"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestUnslothExpertExport(t *testing.T) {
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("opt-in REAP calibration check")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	fixture := func(action, path string) {
		t.Helper()
		cmd := exec.CommandContext(
			t.Context(),
			cfg.Python,
			"-IB",
			filepath.Join("..", "..", "scripts", "tiny_moe.py"),
			action,
			path,
		)
		if b, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(e, string(b))
		}
	}
	fixture("prepare", root)
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	path, calibration := join(root, "base"), join(root, "calibration.jsonl")
	configBefore, weightsBefore := smallFile(join(path, "config.json")), smallFile(join(path, "model.safetensors"))
	if len(configBefore) == 0 || len(weightsBefore) == 0 {
		t.Fatal("incomplete model fixture")
	}
	probe := agentAPI(t, s, "GET", "export/moe-info?model="+url.QueryEscape(path), nil, 200)
	if num(probe, "num_experts") != 8 || num(probe, "top_k") != 2 {
		t.Fatal(probe)
	}
	load := M{"checkpoint_path": path, "op_id": "prune"}
	agentAPI(t, s, "POST", "export/load-checkpoint", load, 200)
	plan := M{"sparsity": 0.25, "num_calibration_samples": 8, "dataset": calibration}
	req := M{"op_id": "prune", "expected_checkpoint": path, "save_directory": "pruned", "reap": plan}
	agentAPI(t, s, "POST", "export/export/base", req, 400)
	s.AllowDatasetFile(calibration)
	agentAPI(t, s, "POST", "export/export/base", req, 200)
	fixture("verify", join(s.workspaceLocation("exports"), "pruned"))
	if !bytes.Equal(configBefore, smallFile(join(path, "config.json"))) ||
		!bytes.Equal(weightsBefore, smallFile(join(path, "model.safetensors"))) {
		t.Fatal("changed original model")
	}
}
