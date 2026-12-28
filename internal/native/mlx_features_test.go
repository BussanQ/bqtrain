package native

import (
	"os"
	"os/exec"
	"runtime"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestMLXDraftAndKV(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("opt-in MLX test")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	model, draft := join(root, "target"), join(root, "draft")
	for _, folder := range []string{model, draft} {
		if out, e := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_model.py"), folder, "--kv-test").CombinedOutput(); e != nil {
			t.Fatal(e, string(out))
		}
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	check := agentAPI(t, s, "POST", "inference/mlx-features", M{"model_path": model}, 200)
	if len(obj(check["mlx_int8_prefill"])) == 0 {
		t.Fatal(check)
	}
	t.Log(encode(check))
	opts := M{
		"model_path":       model,
		"engine":           "mlx-lm",
		"max_seq_length":   1024,
		"spec_draft_model": draft,
		"spec_draft_n_max": 2,
		"mlx_kv_quant":     "8",
	}
	agentAPI(t, s, "POST", "inference/load", opts, 200)
	response := agentAPI(
		t,
		s,
		"POST",
		"inference/chat/completions",
		M{"model": model, "messages": []M{{"role": "user", "content": "blue sky"}}, "temperature": 0.0, "max_tokens": 6},
		200,
	)
	if len(list(response["choices"])) != 1 || num(obj(response["usage"]), "completion_tokens") == 0 {
		t.Fatal(response)
	}
	agentAPI(t, s, "POST", "inference/unload", M{"model_path": model}, 200)
	opts["mlx_kv_quant"] = "tq3.5"
	opts["text_precision"] = "int4"
	agentAPI(t, s, "POST", "inference/load", opts, 200)
	for range 2 {
		res := agentAPI(
			t,
			s,
			"POST",
			"inference/chat/completions",
			M{
				"model":       model,
				"messages":    []M{{"role": "user", "content": "test new prompt cache"}},
				"temperature": 0.0,
				"max_tokens":  8,
			},
			200,
		)
		if num(obj(res["usage"]), "completion_tokens") == 0 {
			t.Fatal(res)
		}
	}
	agentAPI(t, s, "POST", "inference/unload", M{"model_path": model}, 200)
	opts["mlx_ane_prefill"] = true
	opts["mlx_int8_prefill"] = true
	agentAPI(t, s, "POST", "inference/load", opts, 400)
}
