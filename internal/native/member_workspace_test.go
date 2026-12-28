package native

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func workspaceAccount(t *testing.T, host *Service, alias string) (*Service, Identity) {
	t.Helper()
	account := agentAPI(t, host, "POST", "auth/accounts", M{"name": alias, "models": []string{"Fixture/*"}}, 200)
	id := str(account, "id")
	setup, e := host.IssueSetup(id, alias)
	if e != nil {
		t.Fatal(e)
	}
	identity, e := host.SignIn(alias, "fixture-password", str(setup, "code"))
	if e != nil {
		t.Fatal(e)
	}
	member, e := NewMember(
		t.Context(),
		t.TempDir(),
		hostenv.Config{Python: hostenv.Interpreter(host.root, host.cfg)},
		host,
		id,
	)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(member.Close)
	return member, identity
}

func accountRequest(t *testing.T, s *Service, a Identity, method, path string, m M, status int) M {
	t.Helper()
	req := httptest.NewRequest(method, "/api/"+path, strings.NewReader(encode(m)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.MemberRequest(w, req, a)
	if w.Code != status {
		t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body.String())
	}
	var res M
	if e := json.Unmarshal(w.Body.Bytes(), &res); e != nil {
		t.Fatalf("%s %s: %v", method, path, e)
	}
	return res
}

func TestMemberModelBoundary(t *testing.T) {
	s := testService(t)
	a, alice := workspaceAccount(t, s, "alice")
	b, bob := workspaceAccount(t, s, "bob")
	const repo = "fixture/tiny"
	const rev = "1234567890abcdef"
	files := map[string]string{
		"config.json":       `{"architectures":["LlamaForCausalLM"],"model_type":"llama","hidden_size":64}`,
		"model.safetensors": "fixture weights",
		"modeling.py":       "raise RuntimeError",
		"weights.pth":       "not model data",
	}
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/models/"+repo {
			data := manifest{SHA: rev}
			for k, v := range files {
				data.Siblings = append(data.Siblings, sampleFile(k, v))
			}
			json.NewEncoder(w).Encode(data)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/"+repo+"/resolve/"+rev+"/")
		if files[name] == "" || name == "modeling.py" || name == "weights.pth" {
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(files[name]))
	}))
	defer hub.Close()
	for _, member := range []*Service{a, b} {
		for k, v := range map[string]string{"hub_source": "huggingface", "hub_hf_endpoint": hub.URL, "bq_fallback_endpoint": "http://127.0.0.1:1"} {
			if e := member.set(k, v); e != nil {
				t.Fatal(e)
			}
		}
	}
	accountRequest(t, a, alice, "POST", "account/model-plan", M{"repo_id": "forbidden/other"}, 400)
	plan := accountRequest(t, a, alice, "POST", "account/model-plan", M{"repo_id": repo}, 200)
	if plan["revision"] != rev || len(list(plan["variants"])) != 1 {
		t.Fatal(plan)
	}
	accountRequest(t, a, alice, "POST", "hub/download", M{"repo_id": repo, "revision": rev, "download_dir": s.root}, 403)
	accountRequest(t, a, alice, "POST", "hub/download", M{"repo_id": repo, "revision": rev}, 200)
	var path string
	for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
		a.invalidate()
		items := list(accountRequest(t, a, alice, "GET", "account/models", nil, 200)["items"])
		if len(items) > 0 {
			path = str(obj(items[0]), "path")
			break
		}
		time.Sleep(time.Millisecond * 25)
	}
	if !a.memberPath(path) {
		t.Fatal(path, accountRequest(t, a, alice, "GET", "hub/active-downloads?history=true", nil, 200))
	}
	if _, e := os.Stat(join(path, "modeling.py")); !os.IsNotExist(e) {
		t.Fatal("downloaded Python code")
	}
	for _, sibling := range []*Service{s, b} {
		if strings.Contains(encode(sibling.inventory()), path) {
			t.Fatal("cross-account model")
		}
	}
	for _, p := range []string{"inference/load", "train/start", "train/token-preview", "train/diffusion/start"} {
		accountRequest(t, b, bob, "POST", p, M{"model_path": path, "model_name": path, "base_model": path}, 403)
	}
	accountRequest(t, a, alice, "POST", "train/start", M{"model_name": repo, "trust_remote_code": true}, 403)
	accountRequest(t, a, alice, "POST", "train/diffusion/start", M{"base_model": path, "data_dir": s.root}, 403)
	if e := os.WriteFile(join(path, "model.safetensors.index.json"), []byte(`{"weight_map":{"file":"../../secret.safetensors"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	accountRequest(t, a, alice, "POST", "inference/load", M{"model_path": path}, 403)
	agentAPI(t, s, "PATCH", "auth/accounts/"+alice.ID, M{"models": []string{"other/*"}}, 200)
	if len(list(accountRequest(t, a, alice, "GET", "account/models", nil, 200)["items"])) != 0 {
		t.Fatal("revoked grant retained in inventory")
	}
	accountRequest(t, a, alice, "POST", "account/model-plan", M{"repo_id": repo}, 400)
}

func TestMemberTrainingWorkflow(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in offline training")
	}
	s := testService(t)
	s.training.device = "cpu"
	a, alice := workspaceAccount(t, s, "alice")
	rev := strings.Repeat("a", 40)
	cache := join(a.cache(), "models--fixture--tiny-llama")
	if e := os.MkdirAll(join(cache, "refs"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(cache, "refs", "main"), []byte(rev), 0600); e != nil {
		t.Fatal(e)
	}
	path := join(cache, "snapshots", rev)
	cmd := exec.CommandContext(
		t.Context(),
		a.cfg.Python,
		"-IB",
		filepath.Join("..", "..", "scripts", "tiny_model.py"),
		path,
	)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(b))
	}
	dataDir, err := a.datasetDir("uploads", true)
	if err != nil {
		t.Fatal(err)
	}
	defer dataDir.Close()
	data := strings.Repeat(`{"text":"The color of this item is blue."}`+"\n", 12)
	if e := dataDir.WriteFile("data.jsonl", []byte(data), 0600); e != nil {
		t.Fatal(e)
	}
	m := M{
		"model_name":     "fixture/tiny-llama",
		"max_steps":      1,
		"learning_rate":  "2e-4",
		"batch_size":     2,
		"lora_r":         4,
		"lora_alpha":     8,
		"max_seq_length": 128,
		"local_datasets": []string{join(dataDir.Name(), "data.jsonl")},
		"save_steps":     1,
	}
	result := accountRequest(t, a, alice, "POST", "train/start", m, 200)
	for deadline := time.Now().Add(90 * time.Second); a.trainingBusy(); {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(100 * time.Millisecond)
	}
	run := obj(accountRequest(t, a, alice, "GET", "train/runs/"+str(result, "job_id"), nil, 200)["run"])
	if run["status"] != "completed" || num(run, "step") != 1 || !a.memberPath(str(run, "output_dir")) {
		t.Fatal(run)
	}
	if strings.Contains(encode(agentAPI(t, s, "GET", "train/runs", nil, 200)), str(result, "job_id")) {
		t.Fatal("member training exposed to parent workspace")
	}
	t.Log("step 1", run["final_loss"])
	dest := "member-lora"
	memberExport := M{
		"op_id": "export-alice",
		"load":  M{"checkpoint_path": run["output_dir"]},
		"lora":  M{"save_directory": dest, "adapter_format": "peft"},
	}
	accountRequest(t, a, alice, "POST", "export/run", memberExport, 200)
	if _, e := os.Stat(join(a.workspaceLocation("exports"), dest, "adapter_model.safetensors")); e != nil {
		t.Fatal(e)
	}
	memberExport["lora"] = M{"save_directory": join(s.root, "private-directory"), "adapter_format": "peft"}
	accountRequest(t, a, alice, "POST", "export/run", memberExport, 400)
	accountRequest(
		t,
		a,
		alice,
		"POST",
		"inference/load",
		M{"model_path": path, "engine": "transformers", "max_seq_length": 128},
		200,
	)
	models := list(accountRequest(t, a, alice, "GET", "inference/loaded-models", nil, 200)["data"])
	if len(models) != 1 || obj(models[0])["owned"] != true {
		t.Fatal(models)
	}
	modelID := str(obj(models[0]), "id")
	key := accountRequest(t, a, alice, "POST", "auth/member-keys", M{"name": "test", "access": "inference"}, 200)
	runClient := func(want int) {
		req := httptest.NewRequest(
			"POST",
			"/v1/chat/completions",
			strings.NewReader(
				encode(M{"model": modelID, "max_tokens": 2, "messages": []M{{"role": "user", "content": "What color?"}}}),
			),
		)
		req.Header.Set("Authorization", "Bearer "+str(key, "key"))
		w := httptest.NewRecorder()
		s.ServeWebAPI(w, req)
		if w.Code != want {
			t.Fatalf("API %v %s", w.Code, w.Body.String())
		}
	}
	runClient(200)
	agentAPI(t, s, "PATCH", "auth/accounts/"+alice.ID, M{"models": []string{"unrelated/*"}}, 200)
	runClient(404)
	accountRequest(t, a, alice, "POST", "inference/unload", M{"model_path": path}, 200)
}
