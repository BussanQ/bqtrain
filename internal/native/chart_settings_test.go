package native

import (
	"testing"
)

func TestTrainingChartSettings(t *testing.T) {
	s := testService(t)
	const api = "settings/training-charts"
	if o := agentAPI(t, s, "GET", api, nil, 200); o["raw"] != true || o["smooth"] != false || o["window"] != float64(0) {
		t.Fatal(o)
	}
	saved := M{
		"raw":       false,
		"smooth":    true,
		"average":   true,
		"window":    123,
		"smoothing": 0.94,
		"grad_norm": M{"log": true, "clip": 95},
	}
	agentAPI(t, s, "PUT", api, saved, 200)
	for _, v := range []M{{"window": -4}, {"window": 1.5}, {"smoothing": 1}, {"smooth": false, "raw": false}, {"grad_norm": M{"clip": 94, "log": true}}, {"loss": M{"clip": 0, "log": false, "secret": "x"}}, {"average": "1"}, {"name": "other"}} {
		agentAPI(t, s, "PUT", api, v, 400)
	}
	got := agentAPI(t, s, "GET", api, nil, 200)
	if got["smoothing"] != .94 || obj(got["grad_norm"])["log"] != true || num(got, "window") != 123 {
		t.Fatal(got)
	}
}
func TestSparseTrainingHistory(t *testing.T) {
	s := testService(t)
	if _, e := s.db.Exec(`INSERT INTO bq_train_runs(id,request,media,started,record,config) VALUES('metrics','run',0,1,'{"id":"metrics","status":"completed"}','{"model_name":"secret"}')`); e != nil {
		t.Fatal(e)
	}
	for i, pt := range []M{
		{"step": 10, "loss": 0.5, "learning_rate": 1e-4, "epoch": .5},
		{"eval_loss": 1.4, "rl_metrics": M{"eval_reward": 2}},
		{"grad_norm": 0.2, "learning_rate": 1e-5, "video_loss": 0.03},
		{"loss": 0.04, "audio_loss": 0.02, "epoch": .8, "rl_metrics": M{"rewards/chosen": .76}},
	} {
		if _, e := s.db.Exec("INSERT INTO bq_train_metrics(id,step,point) VALUES('metrics',?,?)", 10+i*10, encode(pt)); e != nil {
			t.Fatal(e)
		}
	}
	small, e := s.trainingMetrics("metrics", 2)
	if e != nil || small["truncated"] != true || num(small, "first_step") != 30 || num(small, "last_step") != 40 {
		t.Fatal(small, e)
	}
	data := agentAPI(t, s, "GET", "train/runs/metrics?metrics_only=1", nil, 200)
	for key, want := range map[string]string{"steps": "[10,40]", "loss": "[0.5,0.04]", "lr_step_history": "[10,30]", "eval_steps": "[20]", "grad_norm_steps": "[30]", "audio_loss_steps": "[40]", "video_loss_steps": "[30]", "final_epoch": "0.8", "first_step": "10", "last_step": "40"} {
		if encode(data[key]) != want {
			t.Fatal(key, data)
		}
	}
	if data["config"] != nil || data["truncated"] != nil || num(obj(list(data["rl"])[0]), "step") != 20 {
		t.Fatal(data)
	}
}
