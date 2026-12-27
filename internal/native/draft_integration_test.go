package native

import (
	"net/url"
	"os"
	"os/exec"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestUnslothDraftTraining(t *testing.T) {
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("opt-in draft training")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	if py == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_draft.py"), root)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	for _, test := range []struct{ kind, strategy string }{{"llama", "eagle3"}, {"qwen3", "dspark"}, {"qwen3_5_text", "mtp"}} {
		t.Run(test.strategy, func(t *testing.T) {
			model := join(root, test.kind)
			data := join(model, "example.jsonl")
			s.AllowDatasetFile(data)
			opts := M{"enabled": true, "strategy": test.strategy, "max_examples": 4, "epochs": 1, "draft_steps": 2}
			req := M{
				"model_name":     model,
				"max_seq_length": 256,
				"target_modules": []string{"q_proj", "v_proj"},
				"max_steps":      1,
				"learning_rate":  1e-4,
				"batch_size":     2,
				"lora_r":         4,
				"lora_alpha":     4,
				"local_datasets": []string{data},
				"drafter":        opts,
			}
			support := agentAPI(t, s, "GET", "train/drafter-capability?model_name="+url.QueryEscape(model), nil, 200)
			if support["supported"] != true {
				t.Fatal(support)
			}
			file := "model.safetensors"
			if test.kind == "qwen3_5_text" {
				file = "mtp_head.safetensors"
				if s.training.device == "mlx" {
					req["training_backend"] = "cpu"
				}
			}
			if test.strategy == "eagle3" {
				opts["strategy"] = "auto"
			}
			id := str(agentAPI(t, s, "POST", "train/start", req, 200), "job_id")
			for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
				if time.Now().After(deadline) {
					t.Fatal("training timed out")
				}
				time.Sleep(100 * time.Millisecond)
			}
			detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
			run := obj(detail["run"])
			draft := obj(run["drafter"])
			if run["status"] != "completed" || draft["strategy"] != test.strategy || draft["status"] != "completed" ||
				num(draft, "step") != 2 ||
				draft["loss"] == nil ||
				!nonemptyWeight(join(str(draft, "path"), file)) {
				t.Fatal(run)
			}
			if encode(obj(detail["metrics"])["steps"]) != "[1]" || run["can_resume"] != true {
				t.Fatal("base metrics replaced", run)
			}
			t.Logf("base loss %v, %s loss %v", run["final_loss"], test.strategy, draft["loss"])
		})
	}
}
