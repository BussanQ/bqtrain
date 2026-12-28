package main

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

// Exercise the real metrics API and renderer without launching any trainer.
func TestTrainingChartBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	root := t.TempDir()
	a := localApp(t, root, hostenv.Config{})
	db, e := sql.Open("sqlite3", filepath.Join(root, "workspace", "bqtrain.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	tx, e := db.Begin()
	if e != nil {
		t.Fatal(e)
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO bq_train_runs(id,request,media,started,record,config) VALUES('curve','series',0,1,
 '{"id":"curve","display_name":"Metric fixture","dataset_name":"local.jsonl","model_name":"demo","status":"completed","started_at":1785000000,"ended_at":1785000400,"total_steps":150,"final_step":150,"final_loss":0.7}',
 '{"eval_steps":10,"training_type":"lora"}')`); e != nil {
		t.Fatal(e)
	}
	for n := 1; n <= 150; n++ {
		point := map[string]any{"step": n, "loss": 100.0 / float64(n), "learning_rate": 0.00002, "grad_norm": 1.6}
		if n == 100 {
			point["loss"] = 100000.0
		}
		if n == 110 {
			point["loss"] = 0
		}
		if n%10 == 0 {
			point["eval_loss"] = 108.0 / float64(n)
			point["rl_metrics"] = map[string]float64{
				"rewards/chosen":   1.5,
				"rewards/rejected": -0.4,
				"eval_reward":      0.8,
				"reward":           0.9,
			}
		}
		raw, _ := json.Marshal(point)
		if _, e = tx.Exec("INSERT INTO bq_train_metrics(id,step,point) VALUES('curve',?,?)", n, string(raw)); e != nil {
			t.Fatal(e)
		}
	}
	if e = tx.Commit(); e != nil {
		t.Fatal(e)
	}
	browserFixture(t, a, "charts")
}

func TestDecisionFormBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	root := t.TempDir()
	app := localApp(t, root, hostenv.Config{})
	dir := t.TempDir()
	for _, name := range []string{"model.safetensors", "rl_agent_config.json", "encoder/config.json", "tokenizer/tokenizer.json"} {
		file := filepath.Join(dir, name)
		if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(file, []byte("{}"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	call(t, app, "/api/settings/systemone", "POST", data{"model": dir, "name": "Local decision fixture"})
	browserFixture(t, app, "decision-form")
	if app.State().PID != 0 {
		t.Fatal("unexpected training process")
	}
}
