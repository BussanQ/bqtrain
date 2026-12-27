package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

const recipePrefix = "data-recipe/"

func recipeRequest(t *testing.T, s *Service, method, path string, body M, status int) M {
	t.Helper()
	return workspaceRequest(t, s, method, recipePrefix+path, body, status)
}
func recipeStart(t *testing.T, s *Service, cfg, run M) string {
	t.Helper()
	out := recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg, "run": run}, 200)
	if out["native"] != true || str(out, "job_id") == "" {
		t.Fatal(out)
	}
	return "jobs/" + str(out, "job_id")
}

func recipeWait(t *testing.T, s *Service, path, status string) M {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		snap := recipeRequest(t, s, "GET", path+"/status", nil, 200)
		if snap["status"] == status || status == "approval" && len(list(snap["approvals"])) > 0 {
			return snap
		}
		if recipeTerminal(str(snap, "status")) || time.Now().After(deadline) {
			t.Fatalf("wanted %s, got %s", status, encode(snap))
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRecipeStorage(t *testing.T) {
	s := testService(t)
	item := M{"id": "r", "name": "示例", "createdAt": 11, "updatedAt": 23, "payload": M{"recipe": M{"columns": []M{{"column_type": "expression", "expr": "a", "name": "text"}}}, "ui": M{"custom": true}}}
	run := M{"id": "j", "recipeId": "r", "createdAt": 12, "status": "completed", "lastEventId": 3, "analysis": M{"num_records": 5}}
	legacy := M{"recipes": []M{item}, "executions": []M{run}}
	for _, expected := range []int{1, 0} {
		result := recipeRequest(t, s, "POST", "recipes/import", legacy, 200)
		if num(result, "recipes") != expected || num(result, "executions") != expected {
			t.Fatal(result)
		}
	}
	current := recipeRequest(t, s, "GET", "recipes/r", nil, 200)
	if current["name"] != "示例" || obj(obj(current["payload"])["ui"])["custom"] != true {
		t.Fatal(current)
	}
	current["name"] = "版本二"
	current["baseUpdatedAt"] = 23
	next := recipeRequest(t, s, "PUT", "recipes/r", current, 200)
	if num(next, "updatedAt") != 24 {
		t.Fatal(next)
	}
	recipeRequest(t, s, "PUT", "recipes/r", current, 409)
	current["alsoBaseUpdatedAt"] = []int{24}
	recipeRequest(t, s, "PUT", "recipes/r", current, 200)
	current["baseUpdatedAt"] = "bad"
	current["alsoBaseUpdatedAt"] = nil
	recipeRequest(t, s, "PUT", "recipes/r", current, 409)
	run["status"] = "active"
	run["lastEventId"] = 6
	recipeRequest(t, s, "PUT", "recipes/r/executions/j", run, 200)
	history := recipeRequest(t, s, "GET", "recipes/r/executions", nil, 200)
	if obj(list(history["executions"])[0])["status"] != "completed" {
		t.Fatal(history)
	}
	recipeRequest(t, s, "DELETE", "recipes/r", nil, 200)
	recipeRequest(t, s, "PUT", "recipes/r", item, 410)
	if result := recipeRequest(t, s, "POST", "recipes/import", legacy, 200); num(result, "recipes") != 0 || num(result, "executions") != 0 {
		t.Fatal(result)
	}
	if result := recipeRequest(t, s, "GET", "recipes/r/executions", nil, 200); len(list(result["executions"])) != 0 {
		t.Fatal(result)
	}
	item["id"] = "secret"
	item["payload"] = M{"model_providers": []M{{"api-key": "must-not-save"}}}
	recipeRequest(t, s, "PUT", "recipes/secret", item, 400)
	recipeRequest(t, s, "GET", "recipes/secret", nil, 404)
	for _, run := range []M{{"rows": "invalid"}, {"rows": 1.2}, {"execution_type": "preview", "rows": 10001}, {"rows": 0}, {"run_config": M{"buffer_size": 0}}} {
		v := recipeRequest(t, s, "POST", "validate", M{"recipe": obj(current["payload"])["recipe"], "run": run}, 200)
		if v["valid"] != false || len(list(v["errors"])) == 0 {
			t.Fatal(v)
		}
	}
}

func TestRecipeInterrupted(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		s, err := New(t.Context(), root, hostenv.Config{}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	recipeRequest(t, s, "PUT", "recipes/r", M{"id": "r", "name": "示例", "createdAt": 1, "updatedAt": 2, "payload": M{}}, 200)
	for _, name := range []string{"native", "old"} {
		if err := s.saveJob(M{"id": name, "recipeId": "r", "createdAt": 2, "status": "active", "bqNative": name == "native"}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s = open()
	defer s.Close()
	records := list(recipeRequest(t, s, "GET", "recipes/r/executions", nil, 200)["executions"])
	if len(records) != 2 || obj(records[0])["status"] != "error" || obj(records[1])["status"] != "active" {
		t.Fatal(records)
	}
}

func TestRecipeSeedDocuments(t *testing.T) {
	s := testService(t)
	block := strings.Repeat("b", 32)
	added := workspaceUpload(t, s, recipePrefix+"seed/upload-unstructured-file", "file", map[string]string{"中文.md": "甲乙丙丁戊己庚辛壬"}, map[string]string{"block_id": block}, 200)
	src := M{"block_id": block, "file_ids": []string{str(added, "file_id")}, "unstructured_chunk_size": 4, "unstructured_chunk_overlap": 1, "preview_size": 2}
	info := recipeRequest(t, s, "POST", "seed/inspect-upload", src, 200)
	preview := list(info["preview_rows"])
	if len(preview) != 2 || num(info, "total_rows") != 3 || obj(preview[0])["chunk_text"] != "甲乙丙丁" || obj(preview[1])["chunk_text"] != "丁戊己庚" {
		t.Fatal(info)
	}
	config := M{"seed_config": M{"source": M{"seed_type": "unstructured", "paths": info["resolved_paths"], "chunk_size": 4, "chunk_overlap": 1}},
		"columns":    []M{{"column_type": "expression", "name": "text", "expr": "{{ source_file }} {{ chunk_text }}"}},
		"processors": []M{{"name": "chat", "processor_type": "schema_transform", "template": M{"body": "{{ text }}"}}}}
	job := recipeStart(t, s, config, M{"rows": 4})
	recipeWait(t, s, job, "completed")
	sample := recipeRequest(t, s, "GET", job+"/dataset?processor=chat&offset=2", nil, 200)
	values := list(sample["dataset"])
	if len(values) != 2 || obj(values[0])["body"] != "中文.md 庚辛壬" || obj(values[1])["body"] != "中文.md 甲乙丙丁" {
		t.Fatal(sample)
	}
	grant := recipeRequest(t, s, "GET", job+"/download-url?format=jsonl&processor=chat", nil, 200)
	rec := workspaceCall(t, s, httptest.NewRequest("GET", "/api/data-recipe"+str(grant, "path"), nil), 200)
	if strings.Count(rec.Body.String(), "\n") != 4 || strings.Contains(rec.Body.String(), "chunk_index") {
		t.Fatal(rec.Body.String())
	}
	recipeRequest(t, s, "GET", job+"/download-url?format=parquet", nil, 400)
	recipeRequest(t, s, "GET", job+"/dataset?processor=../", nil, 400)
	recipeRequest(t, s, "DELETE", "seed/unstructured-file/"+block+"/"+str(added, "file_id"), nil, 200)
	recipeRequest(t, s, "POST", "seed/inspect-upload", src, 400)
	if _, _, e := s.documentSeeds(t.Context(), M{"path": join(s.root, "workspace", "bqtrain.db")}, 10); e == nil {
		t.Fatal("non-document read")
	}
	legacy := recipeRequest(t, s, "POST", "seed/inspect-upload", M{"filename": "old.csv", "content_base64": base64.StdEncoding.EncodeToString([]byte("input,output\nq,a\n"))}, 200)
	if obj(list(legacy["preview_rows"])[0])["output"] != "a" {
		t.Fatal(legacy)
	}
}

func recipeProvider(endpoint string, cols ...M) M {
	for _, c := range cols {
		if c["column_type"] != "validation" {
			c["model_alias"] = "model"
		}
	}
	return M{"columns": cols, "model_providers": []M{{"name": "source", "endpoint": endpoint, "provider_type": "openai", "is_local": endpoint == ""}},
		"model_configs": []M{{"provider": "source", "alias": "model", "model": "test", "inference_parameters": M{"max_parallel_requests": 2, "timeout": 4}}}}
}

func TestRecipeCancelAndBusy(t *testing.T) {
	s := testService(t)
	entered := make(chan struct{}, 2)
	finished := make(chan struct{}, 2)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			respond(w, 200, M{})
			return
		}
		var body M
		json.NewDecoder(r.Body).Decode(&body)
		entered <- struct{}{}
		select {
		case <-r.Context().Done():
		case <-time.After(4 * time.Second):
		}
		finished <- struct{}{}
	}))
	defer mock.Close()
	cfg := recipeProvider(mock.URL, M{"column_type": "llm-text", "name": "text", "prompt": "hello"})
	job := recipeStart(t, s, cfg, M{"rows": 8, "execution_type": "full"})
	for range 2 {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("job stalled")
		}
	}
	if !s.Busy() {
		t.Fatal("exit guard missed job")
	}
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 409)
	recipeRequest(t, s, "POST", job+"/cancel", M{}, 200)
	result := recipeWait(t, s, job, "cancelled")
	if result["artifact_path"] != nil || s.recipesBusy() {
		t.Fatal(result)
	}
	entries, err := os.ReadDir(s.recipeDatasetsDir())
	if err != nil || len(entries) != 0 {
		t.Fatal(entries, err)
	}
	for range 2 {
		select {
		case <-finished:
		case <-time.After(2 * time.Second):
			t.Fatal("request not cancelled")
		}
	}
	if out := recipeRequest(t, s, "GET", "jobs/current", nil, 200); out["status"] != "cancelled" {
		t.Fatal(out)
	}
}

func TestRecipeResident(t *testing.T) {
	s := testService(t)
	cfg := recipeProvider("", M{"column_type": "llm-text", "name": "hello", "prompt": "test"})
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	var calls atomic.Int32
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		json.NewDecoder(r.Body).Decode(&req)
		if req["model"] != "alias" || req["stream"] != false || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-only" {
			t.Errorf("bad request %v %v", r.URL, req)
		}
		calls.Add(1)
		respond(w, 200, M{"choices": []M{{"message": M{"content": "你好"}}}})
	}))
	defer m.Close()
	srv := &server{base: m.URL, key: "test-only", id: "test", alias: "alias", q: "Q4", client: m.Client()}
	s.mu.Lock()
	s.models = []*server{srv}
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() }()
	job := recipeStart(t, s, cfg, M{"rows": 3})
	recipeWait(t, s, job, "completed")
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	s.mu.Lock()
	s.models = []*server{{base: m.URL, id: "test", q: "Q4", client: m.Client()}}
	s.mu.Unlock()
	if _, err := s.requestResident(context.Background(), srv, "test", "Q4", "/v1/chat/completions", M{}); err == nil {
		t.Fatal("unexpected model substitution")
	}
}

func TestRecipeRecoverStaging(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		s, err := New(t.Context(), root, hostenv.Config{}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	recipeRequest(t, s, "PUT", "recipes/r", M{"id": "r", "name": "示例", "createdAt": 1, "updatedAt": 2, "payload": M{}}, 200)
	artifacts := s.recipeDatasetsDir()
	makeSpool := func(ch string) *recipeOutput {
		j := &recipeJob{id: strings.Repeat(ch, 32), recipeID: "r", name: "fixture", started: now(), mode: "full", batchSize: 10, status: "pending", target: 3}
		if err := s.saveJob(j.snapshot()); err != nil {
			t.Fatal(err)
		}
		out, err := s.createRecipeOutput(j)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := out.append(M{"v": "ready"}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	complete := makeSpool("a")
	if err := complete.publish(t.Context(), complete.table.Summary(3), false); err != nil {
		t.Fatal(err)
	}
	complete.close()
	// Simulate a crash without calling finish or removing the pending tree.
	drop := makeSpool("b")
	drop.recipeSpool.close()
	drop.parent.Close()
	replaced := makeSpool("c")
	replaced.recipeSpool.close()
	replaced.parent.Close()
	swapped := join(artifacts, replaced.pending)
	if err := os.Rename(swapped, swapped+".backup"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(swapped, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(swapped, "keep.txt"), []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open()
	defer s.Close()
	records := list(recipeRequest(t, s, "GET", "recipes/r/executions", nil, 200)["executions"])
	if len(records) != 3 {
		t.Fatal(records)
	}
	for _, v := range records {
		row := obj(v)
		if row["id"] == complete.job.id {
			if row["status"] != "completed" || num(row, "dataset_rows") != 1 || row["artifact_path"] != complete.job.artifact || num(obj(row["progress"]), "failed") != 2 {
				t.Fatal(row)
			}
		} else if row["status"] != "error" {
			t.Fatal(row)
		}
	}
	if _, err := os.Stat(join(artifacts, drop.pending)); !os.IsNotExist(err) {
		t.Fatal("staging left after crash", err)
	}
	if b, err := os.ReadFile(join(swapped, "keep.txt")); err != nil || string(b) != "unrelated" {
		t.Fatal("replaced directory was modified", err)
	}
	if rows, err := rows(s.db, "SELECT id FROM bq_recipe_staging"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
}
