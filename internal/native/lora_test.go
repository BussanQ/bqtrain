package native

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestLiveGGUFAdapters(t *testing.T) {
	if os.Getenv("BQTRAIN_ADAPTER_TEST") != "1" {
		t.Skip("uses a local llama-server and a synthetic GGUF")
	}
	bin, e := exec.LookPath("llama-server")
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	model, a, b := join(root, "model.gguf"), join(root, "a.gguf"), join(root, "b.gguf")
	cmd := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_gguf.py"), model, a, b)
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	s, e := New(t.Context(), root, hostenv.Config{LlamaDir: filepath.Dir(bin)}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	m := M{
		"engine":           "llama.cpp",
		"model_path":       model,
		"max_seq_length":   1024,
		"llama_extra_args": []any{"--lora", a, "--lora-scaled", b, "-0.25"},
	}
	result := agentAPI(t, s, "POST", "inference/load", m, 200)
	if num(result, "pid") < 1 {
		t.Fatal(result)
	}
	status := func() M {
		req := httptest.NewRequest("GET", "/api/settings/native-runtime?residents_only=true", nil)
		v, e := s.runtimeSettings(req, nil)
		if e != nil {
			t.Fatal(e)
		}
		rows := obj(v)["models"].([]M)
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		return rows[0]
	}
	row := status()
	items := row["adapters"].([]residentAdapter)
	if len(items) != 2 || items[0].Scale != 1 || items[1].Scale != -.25 {
		t.Fatal(items)
	}
	change := M{
		"id":       row["api_id"],
		"pid":      result["pid"],
		"version":  row["adapterVersion"],
		"adapters": []M{{"id": 0, "scale": 0.}, {"id": 1, "scale": .75}},
	}
	reply := agentAPI(t, s, "PUT", "inference/adapters", change, 200)
	agentAPI(t, s, "PUT", "inference/adapters", change, 400)
	row = status()
	items = row["adapters"].([]residentAdapter)
	if items[0].Scale != 0 || items[1].Scale != .75 || num(row, "pid") != num(result, "pid") {
		t.Fatal(reply)
	}
	turn := agentAPI(
		t,
		s,
		"POST",
		"inference/chat/completions",
		M{"model": model, "max_tokens": 2, "messages": []M{{"role": "user", "content": "test"}}},
		200,
	)
	if len(list(turn["choices"])) != 1 {
		t.Fatal(turn)
	}
	t.Log("adapter scales", items[0].Scale, items[1].Scale, "tokens", num(obj(turn["usage"]), "completion_tokens"))
	m["force_reload"] = true
	m["llama_extra_args"] = []any{"--lora", model}
	agentAPI(t, s, "POST", "inference/load", m, 400)
	if num(status(), "pid") != num(result, "pid") {
		t.Fatal("invalid adapter caused eviction")
	}
	agentAPI(t, s, "POST", "inference/unload", M{"model_path": model}, 200)
}
