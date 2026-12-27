//go:build darwin && arm64

package native

import (
	"os"
	"os/exec"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestMLXTrainingModes(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" {
		t.Skip("opt-in MLX training mode check")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	if py == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	base := join(root, "base")
	if b, e := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_model.py"), base).CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	if e := os.WriteFile(join(base, "not_a_model.py"), []byte("raise Exception('unexpected code')"), 0600); e != nil {
		t.Fatal(e)
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(msg string) { t.Log(msg) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	data := join(base, "example.jsonl")
	s.AllowDatasetFile(data)
	for _, mode := range []string{"use_dora", "use_rslora", "full"} {
		t.Run(mode, func(t *testing.T) {
			req := M{
				"model_name":             base,
				"train_on_completions":   true,
				"max_steps":              2,
				"max_seq_length":         128,
				"batch_size":             2,
				"learning_rate":          .0002,
				"local_datasets":         []string{data},
				"target_modules":         []string{"q_proj", "v_proj"},
				"packing":                true,
				"save_steps":             1,
				"save_total_limit":       1,
				"eval_steps":             0.5,
				"lora_r":                 4,
				"lora_alpha":             4,
				"gradient_checkpointing": "unsloth",
				"random_seed":            3407,
			}
			if mode == "full" {
				req["use_lora"] = false
				req["training_type"] = "Full Finetuning"
			} else {
				req[mode] = true
			}
			run := func() M {
				id := str(agentAPI(t, s, "POST", "train/start", req, 200), "job_id")
				for deadline := time.Now().Add(90 * time.Second); s.trainingBusy(); {
					if time.Now().After(deadline) {
						t.Fatal("training timed out")
					}
					time.Sleep(100 * time.Millisecond)
				}
				res := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
				card := obj(res["run"])
				if card["status"] != "completed" || card["artifacts_available"] != true || card["can_resume"] != true ||
					len(list(obj(res["metrics"])["eval_loss"])) == 0 {
					t.Fatal(card)
				}
				if nonemptyWeight(join(str(card, "output_dir"), "not_a_model.py")) {
					t.Fatal("copied unrelated script")
				}
				if _, e := os.Stat(join(str(card, "output_dir"), "checkpoint-1")); !os.IsNotExist(e) {
					t.Fatal("old checkpoint retained")
				}
				return card
			}
			first := run()
			if mode == "full" {
				req["max_steps"] = 3
				req["resume_from_checkpoint"] = first["checkpoint_path"]
				if second := run(); num(second, "final_step") != 3 {
					t.Fatal(second)
				}
			}
		})
	}
}
