package native

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModelFileManagement(t *testing.T) {
	s := testService(t)
	write := func(base, name string) {
		if e := os.MkdirAll(base, 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(join(base, name), []byte("{}"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	cache := join(s.cache(), "models--fixture--model")
	model := join(cache, "snapshots", "1234abcd")
	write(model, "config.json")
	write(model, "model.safetensors")
	dest := M{"repo_id": "fixture/model", "cache_path": cache}
	s.mu.Lock()
	s.models = []*server{{id: "loaded", file: model}}
	s.mu.Unlock()
	impact := agentAPI(t, s, "POST", "hub/delete-impact", dest, 200)
	if len(list(impact["blocked_by"])) == 0 || num(impact, "reclaimed_bytes") != 4 {
		t.Fatal(impact)
	}
	agentAPI(t, s, "DELETE", "hub/delete-cached", dest, 400)
	s.mu.Lock()
	s.models = nil
	s.mu.Unlock()
	agentAPI(t, s, "DELETE", "hub/delete-cached", M{"repo_id": "fixture/other", "cache_path": cache}, 400)
	if _, e := os.Stat(model); e != nil {
		t.Fatal(e)
	}
	private := t.TempDir()
	write(private, "keep.txt")
	if e := os.Symlink(private, join(model, "external")); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "DELETE", "hub/delete-cached", dest, 200)
	if _, e := os.Stat(cache); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if !nonemptyWeight(join(private, "keep.txt")) {
		t.Fatal("followed link outside of snapshot")
	}

	local := join(s.root, "models", "local-model")
	write(local, "config.json")
	write(local, "model.safetensors")
	write(local, "notes.txt")
	agentAPI(t, s, "DELETE", "hub/local/delete", M{"path": local, "id": private}, 400)
	agentAPI(t, s, "DELETE", "hub/local/delete", M{"path": local, "id": local}, 200)
	if _, e := os.Stat(join(local, "model.safetensors")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if !nonemptyWeight(join(local, "notes.txt")) || !nonemptyWeight(join(local, "config.json")) {
		t.Fatal("deleted other assets")
	}
}

func TestGoTrainingExportManifest(t *testing.T) {
	dir := t.TempDir()
	put := func(name string) {
		t.Helper()
		if e := os.WriteFile(join(dir, name), []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"optimizer.safetensors", "modeling_local.py", "credentials.json", "trainer_state.json", "adapter_config.json", "logs.txt"} {
		put(name)
	}
	if _, e := exportFiles(dir, "lora", false); e == nil {
		t.Fatal("missing weights")
	}
	put("adapter_model.safetensors")
	files, e := exportFiles(dir, "lora", false)
	if e != nil || encode(files) != `["adapter_config.json","adapter_model.safetensors"]` {
		t.Fatal(files, e)
	}
	if _, e = exportFiles(dir, "lora", true); e == nil {
		t.Fatal("missing GGUF")
	}
	put("model.safetensors")
	if _, e = exportFiles(dir, "lora", false); e == nil {
		t.Fatal("full model included in an adapter export")
	}
	if e = os.Symlink(filepath.Join(dir, "credentials.json"), filepath.Join(dir, "tokenizer_config.json")); e != nil {
		t.Fatal(e)
	}
	if _, e = exportFiles(dir, "merged", false); e == nil {
		t.Fatal("accepted symlink")
	}
}
