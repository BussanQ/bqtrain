package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestTypedDecisionPayload(t *testing.T) {
	questions := M{
		"color": M{"type": "choice", "instructions": "pick", "criteria": M{"a": "A", "b": "B"}},
		"level": M{"type": "score", "instructions": "rank", "criteria": []any{"low", "mid", "high"}},
		"truth": M{"type": "noul", "instructions": "true?"},
	}
	v := M{"state": M{"text": "abc"}, "questions": questions}
	if _, e := decisionPayload(v); e != nil {
		t.Fatal(e)
	}
	a, e := typedDecision(M{"0": 0.0, "1": 0.0, "2": 0.0}, obj(questions["level"]))
	if e != nil || a["score"] != 1.0 {
		t.Fatal(a, e)
	}
	a, e = typedDecision(M{"false": 1.0, "true": 3.0}, obj(questions["truth"]))
	if e != nil || a["answer"] != true {
		t.Fatal(a, e)
	}
	for _, input := range []any{"file:///any", M{"path": "file"}, "https://host/", "data:image/png;base64,!bad"} {
		v["images"] = []any{input}
		if _, e = decisionPayload(v); e == nil {
			t.Fatal(input)
		}
	}
}

func TestUnslothLayaTraining(t *testing.T) {
	if os.Getenv("BQTRAIN_UNSLOTH_TEST") != "1" {
		t.Skip("independent Laya and Unsloth environment required")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	if py == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	folder := join(root, "tiny")
	cmd := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_laya.py"), folder)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	questions := M{
		"color": M{"type": "choice", "instructions": "what color?", "criteria": M{"blue": "blue", "red": "red"}},
		"level": M{"type": "score", "instructions": "what level?", "criteria": []any{"cold", "hot"}},
		"truth": M{"type": "noul", "instructions": "is blue?"},
	}
	var lines strings.Builder
	for i, item := range []string{"sky", "fire", "water", "fire"} {
		lines.WriteString(
			encode(
				M{
					"state":     M{"item": item},
					"questions": questions,
					"gold":      M{"color": []string{"blue", "red"}[i%2], "level": i % 2, "truth": i%2 == 0},
				},
			) + "\n",
		)
	}
	path := filepath.Join(root, "typed.jsonl")
	if e = os.WriteFile(path, []byte(lines.String()), 0600); e != nil {
		t.Fatal(e)
	}
	s.AllowDatasetFile(path)
	request := M{
		"model_name":             folder,
		"is_decision":            true,
		"decision_head":          "laya",
		"max_seq_length":         512,
		"local_datasets":         []string{path},
		"lora_r":                 4,
		"lora_alpha":             4,
		"batch_size":             1,
		"learning_rate":          1e-4,
		"gradient_checkpointing": "none",
		"save_steps":             1,
		"max_steps":              2,
	}
	id := str(agentAPI(t, s, "POST", "train/start", request, 200), "job_id")
	for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
		if time.Now().After(deadline) {
			t.Fatal("training timed out")
		}
		time.Sleep(100 * time.Millisecond)
	}
	detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
	run := obj(detail["run"])
	if run["status"] != "completed" || run["final_loss"] == nil || run["artifacts_available"] != true {
		t.Fatal(run)
	}
	t.Logf("Laya step %d loss %v", num(run, "final_step"), run["final_loss"])
	out := str(run, "output_dir")
	agentAPI(
		t,
		s,
		"POST",
		"export/run",
		M{"load": M{"checkpoint_path": out}, "merged": []M{{"save_directory": "laya", "format_type": "16-bit (FP16)"}}},
		200,
	)
	dir := join(s.workspaceLocation("exports"), "laya")
	if !layaCheckpoint(dir) {
		t.Fatal("incomplete export")
	}
	answer, e := s.decide(t.Context(), M{"questions": questions, "state": M{"item": "water"}}, dir, 512)
	if e != nil || len(obj(answer["answers"])) != 3 {
		t.Fatal(e, answer)
	}
	t.Logf("reloaded decisions: %s", encode(answer))
}
