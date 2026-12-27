package native

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// Exercise the actual FastDecisionModel library. Like the other training
// checks this uses only synthetic rows and randomly initialized weights.
func TestUnslothDecisionTraining(t *testing.T) {
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("opt-in Unsloth core check")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	if py == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	model := join(root, "tiny-base")
	cmd := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_model.py"), model)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if runtime.GOOS != "darwin" && s.training.device != "cuda" {
		t.Skip("requires MLX or CUDA")
	}
	data := join(root, "choice.jsonl")
	q := M{
		"color": M{
			"type":         "choice",
			"instructions": "What is the color?",
			"criteria":     M{"blue": "a blue object", "red": "a red object"},
		},
	}
	var rows strings.Builder
	for i, value := range []string{"sky", "rose", "water", "fire"} {
		rows.WriteString(
			encode(M{"state": M{"name": value}, "questions": q, "gold": M{"color": []string{"blue", "red"}[i%2]}}) + "\n",
		)
	}
	if e = os.WriteFile(data, []byte(rows.String()), 0600); e != nil {
		t.Fatal(e)
	}
	s.AllowDatasetFile(data)
	body := M{
		"model_name":             model,
		"is_decision":            true,
		"decision_head":          "clef",
		"decision_head_width":    64,
		"target_modules":         []string{"q_proj", "v_proj"},
		"max_seq_length":         512,
		"local_datasets":         []string{data},
		"lora_r":                 4,
		"lora_alpha":             4,
		"batch_size":             1,
		"learning_rate":          1e-4,
		"gradient_checkpointing": "none",
		"save_steps":             1,
	}
	for _, step := range []int{2, 3} {
		body["max_steps"] = step
		id := str(agentAPI(t, s, "POST", "train/start", body, 200), "job_id")
		for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
			if time.Now().After(deadline) {
				t.Fatal("training timed out")
			}
			time.Sleep(100 * time.Millisecond)
		}
		detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
		run := obj(detail["run"])
		if run["status"] != "completed" || run["can_resume"] != true || num(run, "final_step") != step || run["final_loss"] == nil ||
			run["artifacts_available"] != true {
			t.Fatal(run)
		}
		t.Logf("Clef step %d loss %v", step, run["final_loss"])
		if step == 3 && encode(obj(detail["metrics"])["steps"]) != "[3]" {
			t.Fatal(detail)
		}
		body["resume_from_checkpoint"] = run["checkpoint_path"]
		out := str(run, "output_dir")
		if step == 3 {
			choice := obj(q["color"])
			response := agentAPI(
				t,
				s,
				"POST",
				"train/decision/score",
				M{"job_id": id, "state": M{"name": "sky"}, "instructions": choice["instructions"], "criteria": choice["criteria"]},
				200,
			)
			if str(response, "choice") == "" || len(obj(response["probabilities"])) != 2 {
				t.Fatal(response)
			}
			agentAPI(
				t,
				s,
				"POST",
				"export/run",
				M{
					"load":   M{"checkpoint_path": out},
					"lora":   M{"save_directory": "clef"},
					"merged": []M{{"save_directory": "merged-clef", "format_type": "16-bit (FP16)"}},
				},
				200,
			)
			for _, name := range []string{"clef", "merged-clef"} {
				dir := join(s.workspaceLocation("exports"), name)
				if !trainedWeights(dir) || !nonemptyWeight(join(dir, "joint_head.safetensors")) ||
					nonemptyWeight(join(dir, "example.jsonl")) {
					t.Fatal("incorrect export", dir)
				}
			}
		}
		if !nonemptyWeight(join(out, "joint_head.safetensors")) {
			t.Fatal("missing decision head")
		}
	}
}
