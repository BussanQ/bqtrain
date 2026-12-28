package native

import (
	"math"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestRecipeWorkspaceEmbedding(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("requires isolated Python with sentence-transformers")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_TOKEN", "")
	t.Setenv("HF_HUB_CACHE", "")
	t.Setenv("HF_HUB_OFFLINE", "1")
	s := testService(t)
	folder := join(t.TempDir(), "tiny")
	if out, e := exec.CommandContext(t.Context(), s.TrainingPython(), "-IB", join("..", "..", "scripts", "tiny_model.py"), folder).CombinedOutput(); e != nil {
		t.Fatal(string(out), e)
	}
	cfg := recipeProvider("", M{"name": "vector", "column_type": "embedding", "target_column": "text"})
	cfg["columns"] = append(
		[]M{{"name": "text", "column_type": "expression", "expr": "The color is red."}},
		cfg["columns"].([]M)...)
	model := cfg["model_configs"].([]M)[0]
	model["model"] = "local:embedding"
	model["inference_parameters"] = M{"timeout": 100}
	call := func(name string, code int) M {
		return workspaceRequest(t, s, "POST", recipePrefix+name, M{"recipe": cfg, "run": M{"rows": 2}}, code)
	}
	call("jobs", 400)
	data := workspaceRequest(t, s, "PUT", "settings/embedding-model", M{"path": folder, "device": "cpu"}, 200)
	if num(data, "dimensions") != 64 {
		t.Fatal(data)
	}
	job := call("jobs", 200)
	path := "jobs/" + str(job, "job_id")
	for until := time.Now().Add(90 * time.Second); ; {
		state := recipeRequest(t, s, "GET", path+"/status", nil, 200)
		if state["status"] == "completed" {
			break
		}
		if recipeTerminal(str(state, "status")) || time.Now().After(until) {
			t.Fatal(state)
		}
		time.Sleep(100 * time.Millisecond)
	}
	page := recipeRequest(t, s, "GET", path+"/dataset", nil, 200)
	rows := list(page["dataset"])
	if len(rows) != 2 {
		t.Fatal(len(rows))
	}
	for _, r := range rows {
		vector := list(obj(r)["vector"])
		norm := 0.
		for _, value := range vector {
			x := value.(float64)
			norm += x * x
		}
		if len(vector) != 64 || math.Abs(norm-1) > .001 {
			t.Fatal(len(vector), norm)
		}
	}
	t.Logf("embedded %d rows with %d dimensions", len(rows), num(data, "dimensions"))
}
