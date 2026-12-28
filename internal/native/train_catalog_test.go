package native

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTrainingCatalog(t *testing.T) {
	s := testService(t)
	var rejected, public atomic.Int32
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/demo" {
			fmt.Fprint(
				w,
				`{"id":"owner/demo","safetensors":{"total":1073741824},"private":true,"siblings":[{"rfilename":"secret.json"}]}`,
			)
			return
		}
		if r.URL.Path != "/api/datasets" || r.URL.Query().Get("search") != "test data" ||
			r.URL.Query().Get("limit") != "30" ||
			r.URL.Query().Get("sort") != "likes" {
			t.Error(r.URL)
			http.Error(w, "bad", 400)
			return
		}
		if auth := r.Header.Get("Authorization"); auth != "" {
			if auth != "Bearer fixture-token" {
				t.Error("wrong catalog credential")
			}
			rejected.Add(1)
			http.Error(w, "refused", 401)
			return
		}
		public.Add(1)
		fmt.Fprint(
			w,
			`[{"id":"repo/data","gated":"manual","likes":25,"cardData":{"private":"sensitive"}},{"id":"repo/data"},{"id":"a/b/c"}]`,
		)
	}))
	defer fixture.Close()
	if e := s.set("hub_hf_endpoint", fixture.URL); e != nil {
		t.Fatal(e)
	}
	if e := s.set("bq_hf_token_endpoint", fixture.URL); e != nil {
		t.Fatal(e)
	}
	if _, e := s.token("fixture-token"); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "POST", "train/catalog", M{"kind": "models", "query": "/Users/private"}, 400)
	agentAPI(t, s, "POST", "train/catalog", M{"kind": "models", "query": "a/b/c", "resolve": true}, 400)
	res := agentAPI(t, s, "POST", "train/catalog", M{"kind": "datasets", "query": "test data", "sort": "likes"}, 200)
	if rejected.Load() != 1 || public.Load() != 1 || res["token_rejected"] != true ||
		strings.Contains(encode(res), "sensitive") ||
		len(list(res["rows"])) != 1 ||
		obj(list(res["rows"])[0])["gated"] != true {
		t.Fatal(rejected.Load(), public.Load(), res)
	}
	res = agentAPI(t, s, "POST", "train/catalog", M{"kind": "models", "query": "demo", "resolve": true}, 200)
	row := obj(list(res["rows"])[0])
	if row["id"] != "owner/demo" || obj(row["memory"])["full"] != 16.0 || strings.Contains(encode(row), "secret.json") {
		t.Fatal(row)
	}
}
func TestTrainingRepositoryNames(t *testing.T) {
	for _, v := range []string{"a", "repo-2", "owner/repo", "owner/_d.3", strings.Repeat("x", 96)} {
		if !validTrainingRepo(v) {
			t.Error(v)
		}
	}
	for _, v := range []string{"", "-model", "repo..v", "x--y", "invalid/.x", "/x", "x/", "a/b/c", "a/b.git", "model-", "a.", "a?#", strings.Repeat("x", 97)} {
		if validTrainingRepo(v) {
			t.Error(v)
		}
	}
}
func TestTrainingLocalChoices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("OLLAMA_MODELS", t.TempDir())
	s := testService(t)
	root := join(s.root, workspaceDir, "outputs", "complete")
	if e := os.MkdirAll(root, 0700); e != nil {
		t.Fatal(e)
	}
	for name, value := range map[string]string{"model.safetensors": "fixture", "config.json": `{"num_hidden_layers":16,"hidden_size":2048,"intermediate_size":4096,"model_type":"llama"}`} {
		if e := os.WriteFile(join(root, name), []byte(value), 0600); e != nil {
			t.Fatal(e)
		}
	}
	s.invalidate()
	res := agentAPI(t, s, "GET", "train/local-models", nil, 200)
	for _, v := range list(res["models"]) {
		row := obj(v)
		if row["path"] == root && row["source"] == "bqtrain" && row["memory"] != nil &&
			obj(row["capabilities"])["can_train"] == true {
			return
		}
	}
	t.Fatal("training output missing from model choices")
}

func TestTrainingSources(t *testing.T) {
	s := testService(t)
	makeFile := func(name string) {
		t.Helper()
		path := join(s.cache(), name)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte("data"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	lookup := func() M {
		return agentAPI(t, s, "POST", "train/source-status", M{"model": "org/base", "dataset": "org/text"}, 200)
	}
	if res := lookup(); res["model"] != "missing" || res["dataset"] != "missing" {
		t.Fatal(res)
	}
	makeFile("models--org--base/snapshots/abcdef123/config.json")
	makeFile("datasets--org--text/blobs/download.incomplete")
	if res := lookup(); res["model"] != "missing" || res["dataset"] != "partial" ||
		num(res, "dataset_partial_bytes") != 4 {
		t.Fatal(res)
	}
	makeFile("models--org--base/snapshots/abcdef123/model.safetensors")
	if res := lookup(); res["model"] != "cached" {
		t.Fatal(res)
	}
	if res := agentAPI(t, s, "POST", "train/source-status", M{"model": "/local/path"}, 200); res["model"] != "unknown" {
		t.Fatal(res)
	}
}

func TestMemberTrainingCatalog(t *testing.T) {
	s := testService(t)
	member, a := workspaceAccount(t, s, "trainer")
	for _, repo := range []string{"fixture--allowed", "other--no"} {
		root := join(member.cache(), "models--"+repo, "snapshots", "abcdef12345678")
		if e := os.MkdirAll(root, 0700); e != nil {
			t.Fatal(e)
		}
		for name, value := range map[string]string{"config.json": `{"model_type":"llama"}`, "model.safetensors": "fixture"} {
			if e := os.WriteFile(join(root, name), []byte(value), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	member.invalidate()
	local := accountRequest(t, member, a, "GET", "train/local-models", nil, 200)
	if !strings.Contains(encode(local), "fixture/allowed") || strings.Contains(encode(local), "other/no") {
		t.Fatal("unscoped training candidates")
	}
	accountRequest(t, member, a, "POST", "train/source-status", M{"dataset": "public/test"}, 200)
	req := httptest.NewRequest("POST", "/api/train/catalog", nil)
	if _, e := member.trainingCatalog(req, M{"kind": "models"}); e != noAccess {
		t.Fatal("model access not filtered")
	}
}

func TestTrainingHubShorthand(t *testing.T) {
	s := testService(t)
	var calls atomic.Int32
	text := "{\"text\":\"sample\"}\n"
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer bound" {
			t.Error("wrong credentials")
		}
		switch r.URL.Path {
		case "/api/models/demo":
			respond(w, 200, M{"modelId": "org/demo"})
		case "/org/demo/resolve/main/config.json", "/org/demo/resolve/" + fixtureDatasetRev + "/config.json":
			respond(w, 200, M{"model_type": "demo", "hidden_size": 16, "num_hidden_layers": 4})
		case "/api/models/org/demo":
			respond(w, 200, M{"sha": fixtureDatasetRev, "siblings": []M{{"rfilename": "config.json"}}})
		case "/api/datasets/demo":
			respond(w, 200, M{"id": fixtureDataset})
		case "/api/datasets/" + fixtureDataset:
			respond(w, 200, M{"sha": fixtureDatasetRev, "siblings": []M{{"rfilename": "train.jsonl", "size": len(text)}}})
		case "/datasets/" + fixtureDataset + "/resolve/" + fixtureDatasetRev + "/train.jsonl":
			fmt.Fprint(w, text)
		case "/api/models/bad":
			respond(w, 200, M{"id": "../private"})
		case "/api/datasets/bad":
			respond(w, 200, M{"id": "otheralias"})
		default:
			t.Errorf("unexpected Hub request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()
	for _, k := range []string{"hub_hf_endpoint", "bq_hf_token_endpoint"} {
		if e := s.set(k, fixture.URL); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.token("bound"); e != nil {
		t.Fatal(e)
	}
	model := agentAPI(t, s, "GET", "models/config/demo", nil, 200)
	if model["repo_id"] != "org/demo" || model["model_type"] != "demo" {
		t.Fatal(model)
	}
	scan := agentAPI(t, s, "POST", "models/remote-code-scan", M{"model_name": "demo"}, 200)
	if scan["revision"] != fixtureDatasetRev || scan["requires_trust_remote_code"] != false {
		t.Fatal(scan)
	}
	body := M{"dataset_name": "demo"}
	options := datasetCall(t, s, "POST", "hub-options", body, 200)
	if options["repo_id"] != fixtureDataset || len(list(options["splits"])) != 1 {
		t.Fatal(options)
	}
	preview := datasetCall(t, s, "POST", "check-format", body, 200)
	if !strings.HasPrefix(str(preview, "resolved_path"), "hf://datasets/"+fixtureDataset+"?") ||
		num(preview, "total_rows") != 1 {
		t.Fatal(preview)
	}
	agentAPI(t, s, "GET", "models/config/bad", nil, 400)
	datasetCall(t, s, "POST", "hub-options", M{"dataset_name": "bad"}, 400)
	before := calls.Load()
	r := httptest.NewRequest("POST", "/", nil)
	for _, sel := range []datasetSelection{{name: "demo", cache: t.TempDir()}, {name: "demo", localOnly: true}, {name: "demo", source: "modelscope"}, {name: "demo", hfToken: "temporary"}, {name: "demo", revision: fixtureDatasetRev}} {
		if _, err := s.openDatasetRepository(r, sel); err == nil {
			t.Error(sel)
		}
	}
	if _, err := s.hubOrigin(r, "demo", "huggingface", false); err == nil {
		t.Error("unqualified download accepted")
	}
	if calls.Load() != before {
		t.Fatal("network used for a pinned, local or mismatched source")
	}
}
