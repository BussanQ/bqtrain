package native

import (
	"os"
	"testing"
)

func TestPickerMemory(t *testing.T) {
	s := testService(t)
	root := t.TempDir()
	id := join(root, "demo-Q4_K_M.gguf")
	draft := join(root, "draft.gguf")
	if e := os.WriteFile(draft, make([]byte, 2048), 0600); e != nil {
		t.Fatal(e)
	}
	w := weight{path: id, format: "gguf", repo: "demo/repo", size: 1 << 20, q: "Q4_K_M"}
	info := M{
		"attention.head_count":    4,
		"embedding_length":        64,
		"attention.head_count_kv": 2,
		"block_count":             3,
		"context_length":          4096,
	}
	prefs := M{"max_seq_length": 1024, "spec_draft_model": draft, "kv_cache_dtype": "q8_0"}
	plan := s.pickerMemory(w, info, prefs, "llama.cpp")
	if num(plan, "n_ctx") != 1024 || num(plan, "draft_bytes") != 2048 || num(plan, "weights_bytes") != 1<<20+2048 ||
		num(plan, "kv_bytes") != 2*16*2*3*1024*17/16 {
		t.Fatal(plan)
	}
	if prefs["cache_type_kv"] != nil {
		t.Fatal("mutated profile")
	}
	srv := newResident(w.path, w.q, w, info, M{"max_seq_length": 512, "spec_draft_model": draft})
	srv.engine = "llama.cpp"
	s.mu.Lock()
	s.models = []*server{srv}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() }()
	if e := s.set(overrides, M{id: prefs}); e != nil {
		t.Fatal(e)
	}
	data := agentAPI(t, s, "GET", "inference/models?picker=true", nil, 200)
	row := obj(list(data["data"])[0])
	if row["repo_id"] != w.repo || num(obj(row["memory"]), "n_ctx") != 512 ||
		num(obj(row["memory"]), "draft_bytes") != 2048 {
		t.Fatal(row)
	}
	if obj(data["capacity"])["ram"] == nil {
		t.Fatal(data["capacity"])
	}
	public := agentAPI(t, s, "GET", "inference/loaded-models", nil, 200)
	if public["capacity"] != nil || obj(list(public["data"])[0])["memory"] != nil {
		t.Fatal(public)
	}
}
