package native

import "testing"

func TestTrainStepGuidance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	m := M{"batch_size": 2, "accumulation": 2, "data_parallel": 2}
	ask := func(status int) M { return agentAPI(t, s, "POST", "train/step-guidance", m, status) }
	for _, tc := range []struct {
		rows, pass, n int
		reason        string
	}{{1, 1, 30, "floor"}, {240, 30, 30, "pass"}, {4097, 513, 513, "pass"}, {24001, 3001, 3000, "cap"}} {
		m["rows"] = tc.rows
		if v := ask(200); v["reason"] != tc.reason || num(v, "pass_steps") != tc.pass || num(v, "suggested") != tc.n {
			t.Fatal(v)
		}
	}
	m["slice_start"], m["slice_end"], m["holdout"] = 3, 103, true
	m["generations"] = 4
	if v := ask(200); num(v, "rows") != 90 || num(v, "batch") != 2 || num(v, "pass_steps") != 45 ||
		num(v, "validation_rows") != 11 {
		t.Fatal(v)
	}
	m["generations"] = 3
	ask(400)
	m["generations"] = 1
	m["slice_start"] = 104
	ask(400)
	m["slice_start"] = 1.2
	ask(400)
}

func TestTrainCacheAdvisory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	const endpoint = "train/cache-status"
	root := t.TempDir()
	m := M{
		"model_name":         "fixture/model",
		"model_local_path":   join(root, "gone"),
		"dataset_local_path": root,
		"hf_dataset":         "org/data",
	}
	info := agentAPI(t, s, "POST", endpoint, m, 200)
	if info["model_missing"] != true || info["model_can_download"] != true || info["dataset_missing"] != nil {
		t.Fatal(info)
	}
	m["model_name"] = join(root, "model")
	m["dataset_local_path"] = join(root, "gone-dataset")
	info = agentAPI(t, s, "POST", endpoint, m, 200)
	if info["model_can_download"] != false || info["dataset_missing"] != true || info["dataset_can_download"] != true {
		t.Fatal(info)
	}
	m["model_local_path"] = "../bad"
	agentAPI(t, s, "POST", endpoint, m, 400)
}
