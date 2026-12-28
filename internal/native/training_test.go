package native

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// A short-lived executable speaks the same framed protocol as the numerical
// libraries. No large dependency or model is needed to test the Go scheduler.
func trainingFixture(t *testing.T) (*Service, M) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process fixture")
	}
	py, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("needs Python 3 standard library")
	}
	root := t.TempDir()
	script := join(root, "worker")
	code := `#!` + py + `
import json,sys,time,os,pathlib
data=json.load(sys.stdin)
c=data["config"]
assert "access-test-value" not in str(sys.argv)
assert "BQTRAIN_SECRET" not in os.environ
def emit(**values):print("BQ_EVENT "+json.dumps(values),flush=True)
if sys.argv[-1]=="preview":
    emit(event="result",samples=[])
    sys.exit()
if sys.argv[-1]=="decision":
    assert set(c)<=set(("model_name","layout","questions","state","images","audio","max_seq_length"))
    emit(event="result",answers={key:{"type":"noul","noul":0.75} for key in c["questions"]},usage={"input_tokens":42})
    sys.exit()
if c["model_name"]=="offload-fixture":
    rank=int(os.environ["RANK"])
    emit(event="offload",rank=12,step=4,optimizer=rank==1,groups=[{"total_layers":4,"window":{"copies":5,"copy_ms":7},"disk_dir":"not-public","positions":[{"index":3,"device":rank,"state":"copying"}]}])
    emit(event="progress",step=rank+1)
    emit(event="result",primary=rank==0)
    sys.exit()
if c["model_name"] in ("ddp-fixture","rank-failure"):
    assert os.environ["WORLD_SIZE"]=="2" and os.environ["LOCAL_WORLD_SIZE"]=="2"
    assert os.environ["RANK"]==os.environ["LOCAL_RANK"]
    assert os.environ["BQTRAIN_DDP_STORE"]
    if os.environ["RANK"]=="1":
        if c["model_name"]=="rank-failure":
            time.sleep(.08)
            emit(event="error",message="rank-one-error")
            sys.exit(2)
        emit(event="progress",phase="training",step=99,total_steps=99,loss=99)
        time.sleep(90)
        sys.exit(3)
if c["model_name"]=="gpu-fixture":
    assert os.environ["CUDA_VISIBLE_DEVICES"]=="0" and c["gpu_ids"]==[1]
if c["model_name"]=="broken":
    emit(event="error",message="Failed reading "+data["token"])
    sys.exit(2)
out=pathlib.Path(c["output_dir"])
if c["model_name"]=="draft-fixture":
    if sys.argv[-1]=="draft":
        emit(event="draft",strategy="eagle3",step=1,total_steps=5,loss=1.5)
        emit(event="error",message="draft-error")
        sys.exit(2)
    (out/"adapters.safetensors").write_bytes(b"1234")
    (out/"adapter_config.json").write_text('{"lora_parameters":{"rank":4}}')
    emit(event="progress",phase="training",step=2,total_steps=2,loss=0.75)
    emit(event="result",stopped=False)
    sys.exit()
emit(event="progress",phase="training",step=1,total_steps=4,loss=2.5,learning_rate=0.003)
while not (out/".stop").exists():time.sleep(.01)
dest=out/"checkpoint-2"
dest.mkdir()
(dest/"adapters.safetensors").write_bytes(b"1234")
(dest/"adapter_config.json").write_text('{"lora_parameters":{"rank":4}}')
(dest/"optimizer.safetensors").write_bytes(b"123")
(dest/"bq_state.json").write_text('{"step":2,"model":"fixture"}')
emit(event="progress",step=2,total_steps=4,loss=1.25,eval_loss=2.1,learning_rate=0.002)
emit(event="checkpoint",step=2)
emit(event="result",stopped=True)
`
	if e = os.WriteFile(script, []byte(code), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("BQTRAIN_SECRET", "ambient")
	s, e := New(t.Context(), root, hostenv.Config{Python: script}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	path := join(root, "tiny.jsonl")
	if e = os.WriteFile(path, []byte("{\"text\":\"abc\"}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	s.AllowDatasetFile(path)
	return s, M{
		"model_name":            "fixture",
		"start_request_id":      "fixture-1",
		"max_steps":             4,
		"learning_rate":         "2e-4",
		"local_datasets":        []string{path},
		"hf_token":              "access-test-value",
		"wandb_token":           "private-wandb-value",
		"custom_format_mapping": M{"secret_access_key": "private-s3-value"},
	}
}
func waitTrain(t *testing.T, s *Service, phase string) M {
	t.Helper()
	until := time.Now().Add(8 * time.Second)
	for {
		v := agentAPI(t, s, "GET", "train/status", nil, 200)
		if v["phase"] == phase {
			return v
		}
		if time.Now().After(until) || v["phase"] == "failed" {
			t.Fatal(v)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestGoTrainingLifecycle(t *testing.T) {
	s, m := trainingFixture(t)
	id := str(agentAPI(t, s, "POST", "train/start", m, 200), "job_id")
	if id == "" || !s.Busy() {
		t.Fatal("job not reserved")
	}
	if r := agentAPI(t, s, "POST", "train/start", m, 200); r["job_id"] != id {
		t.Fatal(r)
	}
	m["start_request_id"] = "fixture-2"
	agentAPI(t, s, "POST", "train/start", m, 400)
	agentAPI(
		t,
		s,
		"POST",
		"export/run",
		M{"load": M{"checkpoint_path": "any/model"}, "lora": M{"save_directory": "copy"}},
		400,
	)
	agentAPI(t, s, "POST", "train/stop", M{"expected_job_id": "wrong"}, 400)
	agentAPI(t, s, "POST", "train/reset", M{"expected_job_id": id}, 400)
	agentAPI(t, s, "DELETE", "train/runs/"+id, nil, 400)
	if req := agentAPI(t, s, "GET", "train/start-requests/fixture-1", nil, 200); req["job_id"] != id ||
		req["state"] != "accepted" {
		t.Fatal(req)
	}
	agentAPI(t, s, "POST", "train/start-requests/fixture-1/acknowledge", M{}, 200)
	waitTrain(t, s, "training")
	if s.TrainingPID() == 0 || !strings.Contains(s.TrainingSummary(), "1 / 4") {
		t.Fatal("no live summary")
	}
	w := httptest.NewRecorder()
	stream := httptest.NewRequest("POST", "/api/train/progress?expected_job_id="+id, nil)
	done := make(chan struct{})
	go func() { defer close(done); s.Handle(w, stream) }()
	agentAPI(t, s, "POST", "train/stop", M{"save": true, "expected_job_id": id}, 200)
	state := waitTrain(t, s, "stopped")
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not close")
	}
	if !strings.Contains(w.Body.String(), "event: complete") || s.Busy() || s.TrainingPID() != 0 ||
		num(obj(state["details"]), "step") != 2 {
		t.Fatal(state, w.Body)
	}
	path := "train/runs/" + id
	item := agentAPI(t, s, "GET", path, nil, 200)
	if strings.Contains(encode(item), "private-") || strings.Contains(encode(item), "access-test-value") {
		t.Fatal("stored a credential")
	}
	run := obj(item["run"])
	if run["artifact_path"] != run["checkpoint_path"] || run["can_delete_artifacts"] != true ||
		run["can_resume"] != true ||
		encode(obj(item["metrics"])["eval_steps"]) != "[2]" ||
		len(list(obj(item["metrics"])["steps"])) != 2 {
		t.Fatal(item)
	}
	agentAPI(t, s, "PATCH", path, M{"display_name": "测试"}, 200)
	agentAPI(t, s, "POST", "train/reset", M{"expected_job_id": id}, 200)
	if v := agentAPI(t, s, "GET", "train/runs?limit=1", nil, 200); obj(list(v["runs"])[0])["display_name"] != "测试" {
		t.Fatal(v)
	}
	export := M{"load": M{"checkpoint_path": run["checkpoint_path"]}, "lora": M{"save_directory": "saved"}}
	if v := agentAPI(t, s, "POST", "export/run", export, 200); v["phase"] != "success" {
		t.Fatal(v)
	}
	for _, bad := range []string{"saved", "../overwrite"} {
		obj(export["lora"])["save_directory"] = bad
		agentAPI(t, s, "POST", "export/run", export, 400)
	}
	agentAPI(t, s, "DELETE", path+"?delete_artifacts=true", nil, 200)
	if _, e := os.Stat(str(run, "output_dir")); !os.IsNotExist(e) {
		t.Fatal("artifact left behind")
	}
	if _, e := os.Stat(join(s.workspaceLocation("exports"), "saved", "adapters.safetensors")); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(join(s.root, "studio")); !os.IsNotExist(e) {
		t.Fatal("created legacy workspace")
	}
}
func TestGoTrainingConcurrentStart(t *testing.T) {
	s, m := trainingFixture(t)
	var wg sync.WaitGroup
	ch := make(chan string, 10)
	for range 10 {
		wg.Go(func() {
			req := httptest.NewRequest("POST", "/api/train/start", strings.NewReader(encode(m)))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			s.Handle(w, req)
			var response M
			_ = json.Unmarshal(w.Body.Bytes(), &response)
			ch <- str(response, "job_id")
		})
	}
	wg.Wait()
	close(ch)
	state := waitTrain(t, s, "training")
	for id := range ch {
		if id != state["job_id"] {
			t.Fatal("duplicate job", id, state)
		}
	}
	agentAPI(t, s, "POST", "train/stop", M{"save": false, "expected_job_id": state["job_id"]}, 200)
	waitTrain(t, s, "stopped")
	if n := num(agentAPI(t, s, "GET", "train/runs", nil, 200), "total"); n != 1 {
		t.Fatal(n)
	}
}
func TestGoTrainingValidation(t *testing.T) {
	s, m := trainingFixture(t)
	for key, val := range map[string]any{"learning_rate": "NaN", "max_steps": 0, "batch_size": -1, "start_request_id": "../outside", "local_datasets": []string{join(s.root, "config.json")}, "trust_remote_code": true, "gpu_ids": []int{999}} {
		old := m[key]
		m[key] = val
		agentAPI(t, s, "POST", "train/start", m, 400)
		m[key] = old
	}
	m["model_name"] = "broken"
	agentAPI(t, s, "POST", "train/start", m, 200)
	if v := waitTrain(t, s, "failed"); strings.Contains(encode(v), "access-test-value") {
		t.Fatal("sensitive log")
	}
}

func TestGoTrainingS3(t *testing.T) {
	s := testService(t)
	m := M{"bucket": "bqtrain-demo", "prefix": "training/", "use_iam_role": true}
	validate := func() error { return s.validateTrainingData(t.Context(), M{"s3_config": m}) }
	if err := validate(); err != nil {
		t.Fatal(err)
	}
	for key, value := range (M{"bucket": "bucket/dir", "prefix": 3, "use_iam_role": false}) {
		old := m[key]
		m[key] = value
		if validate() == nil {
			t.Fatalf("accepted invalid %s", key)
		}
		m[key] = old
	}
	m["use_iam_role"], m["access_key_id"], m["secret_access_key"] = false, "test-id", "test-secret"
	if err := validate(); err != nil {
		t.Fatal(err)
	}
	saved := obj(safeTrainingConfig(M{"s3_config": m})["s3_config"])
	if saved["prefix"] != "training/" || saved["access_key_id"] != nil || saved["secret_access_key"] != nil {
		t.Fatal("invalid persisted S3 configuration")
	}
}

func TestGoMediaTrainingData(t *testing.T) {
	s := testService(t)
	buf := new(bytes.Buffer)
	form := multipart.NewWriter(buf)
	form.WriteField("name", "demo")
	form.WriteField("create_only", "true")
	file, e := form.CreateFormFile("files", "tiny.png")
	if e != nil {
		t.Fatal(e)
	}
	if e = png.Encode(file, image.NewRGBA(image.Rect(0, 0, 3, 5))); e != nil {
		t.Fatal(e)
	}
	form.Close()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/train/diffusion/dataset", buf)
	r.Header.Set("Content-Type", form.FormDataContentType())
	s.Handle(w, r)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"image_count":1`) {
		t.Fatal(w.Body)
	}
	root := "train/diffusion/dataset/demo/"
	agentAPI(t, s, "PUT", root+"caption/tiny.png", M{"caption": "描述"}, 200)
	result := agentAPI(t, s, "GET", root+"images", nil, 200)
	if obj(list(result["images"])[0])["caption"] != "描述" {
		t.Fatal(result)
	}
	agentAPI(t, s, "DELETE", root+"image/tiny.png", nil, 200)
	if info := agentAPI(t, s, "GET", "train/diffusion/info", nil, 200); len(list(info["families"])) == 0 {
		t.Fatal(info)
	}
}

func TestGoTrainingRecovery(t *testing.T) {
	s, m := trainingFixture(t)
	id := str(agentAPI(t, s, "POST", "train/start", m, 200), "job_id")
	waitTrain(t, s, "training")
	if brief := agentAPI(t, s, "GET", "train/status?brief=true", nil, 200); brief["metric_history"] != nil ||
		brief["is_training_running"] != true {
		t.Fatal(brief)
	}
	agentAPI(t, s, "POST", "train/stop", M{"expected_job_id": id, "save": true}, 200)
	waitTrain(t, s, "stopped")
	detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
	record := obj(detail["run"])
	cp := str(record, "checkpoint_path")
	if !checkpointReady(cp) {
		t.Fatal("no complete checkpoint")
	}
	if _, e := s.db.Exec("UPDATE bq_train_runs SET record=json_set(record,'$.status','running') WHERE id=?", id); e != nil {
		t.Fatal(e)
	}
	s.Close()
	fresh, e := New(t.Context(), s.root, s.cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	if fresh.Busy() || fresh.TrainingPID() != 0 {
		t.Fatal("unexpected automatic restart")
	}
	restored := obj(agentAPI(t, fresh, "GET", "train/runs/"+id, nil, 200)["run"])
	if restored["status"] != "failed" || restored["can_resume"] != true || restored["checkpoint_path"] != cp {
		t.Fatal(restored)
	}
	for _, f := range m["local_datasets"].([]string) {
		fresh.AllowDatasetFile(f)
	}
	m["start_request_id"] = "restore"
	m["resume_from_checkpoint"] = cp
	m["max_steps"] = float64(2)
	agentAPI(t, fresh, "POST", "train/start", m, 400)
	m["max_steps"] = float64(4)
	// An otherwise complete checkpoint at the same path can now belong to
	// another job. A rename during this interval must remain reversible.
	marker := join(str(record, "output_dir"), trainingMarker)
	if e = os.WriteFile(marker, []byte("another-run"), 0600); e != nil {
		t.Fatal(e)
	}
	renamed := agentAPI(t, fresh, "PATCH", "train/runs/"+id, M{"display_name": "恢复测试"}, 200)
	if renamed["can_resume"] != false || renamed["can_delete_artifacts"] != false {
		t.Fatal(renamed)
	}
	agentAPI(t, fresh, "POST", "train/start", m, 400)
	if e = os.WriteFile(marker, []byte(id), 0600); e != nil {
		t.Fatal(e)
	}
	renamed = obj(agentAPI(t, fresh, "GET", "train/runs/"+id, nil, 200)["run"])
	if renamed["can_resume"] != true || renamed["display_name"] != "恢复测试" {
		t.Fatal(renamed)
	}
	backup := join(s.root, "optimizer")
	if e = os.Rename(join(cp, "optimizer.safetensors"), backup); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, fresh, "POST", "train/start", m, 400)
	if obj(agentAPI(t, fresh, "GET", "train/runs/"+id, nil, 200)["run"])["can_resume"] != false {
		t.Fatal("missing optimizer was accepted")
	}
	if e = os.Rename(backup, join(cp, "optimizer.safetensors")); e != nil {
		t.Fatal(e)
	}
	if fresh.training.device != "mlx" {
		fresh.training.device = "mlx"
	} // process fixture simulates MLX on any host
	child := str(agentAPI(t, fresh, "POST", "train/start", m, 200), "job_id")
	if child == id || child == "" {
		t.Fatal(child)
	}
	waitTrain(t, fresh, "training")
	fresh.Close()
	if fresh.Busy() || fresh.TrainingPID() != 0 {
		t.Fatal("running task leaked on close")
	}
	reopened, e := New(t.Context(), s.root, s.cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer reopened.Close()
	detail = agentAPI(t, reopened, "GET", "train/runs/"+child, nil, 200)
	if obj(detail["run"])["status"] != "failed" || obj(detail["config"])["resumed_from_job_id"] != id {
		t.Fatal(detail)
	}
}

func TestGoTrainingRedaction(t *testing.T) {
	v := safeTrainingConfig(
		M{
			"maxTokens":   128,
			"num_tokens":  42,
			"_splits":     "private",
			"accessKeyId": "private",
			"options": []any{
				[]any{
					M{
						"apiKey":                "private",
						"token":                 "private",
						"aws_secret_access_key": "private",
						"tokens_per_second":     20,
					},
				},
			},
		},
	)
	if strings.Contains(encode(v), "private") || num(v, "maxTokens") != 128 || num(v, "num_tokens") != 42 ||
		!strings.Contains(encode(v), "tokens_per_second") {
		t.Fatal(v)
	}
}

func TestGoTrainingSDXLHeader(t *testing.T) {
	for _, complete := range []bool{true, false} {
		m := M{"conditioner.embedders.1.model.text_projection": M{}, "model.diffusion_model.input_blocks.0.0.weight": M{}}
		if complete {
			m["first_stage_model.encoder.conv_in.weight"] = M{}
		}
		b := new(bytes.Buffer)
		header := encode(m)
		binary.Write(b, binary.LittleEndian, uint64(len(header)))
		b.WriteString(header)
		b.WriteString("weights")
		if ok, e := sdxlHeader(b); e != nil || ok != complete || b.String() != "weights" {
			t.Fatal(ok, e)
		}
	}
	if _, e := sdxlHeader(strings.NewReader("broken file")); e == nil {
		t.Fatal("read unbounded header")
	}
}

func TestGoTrainingArtifactOwnership(t *testing.T) {
	s, m := trainingFixture(t)
	id := str(agentAPI(t, s, "POST", "train/start", m, 200), "job_id")
	waitTrain(t, s, "training")
	agentAPI(t, s, "POST", "train/stop", M{"save": true, "expected_job_id": id}, 200)
	waitTrain(t, s, "stopped")
	path := "train/runs/" + id
	drop := path + "?delete_artifacts=true"
	run := obj(agentAPI(t, s, "GET", path, nil, 200)["run"])
	dir := str(run, "output_dir")
	ck := str(run, "checkpoint_path")
	model := join(ck, "adapters.safetensors")
	for _, srv := range []*server{{file: ck}, {dependencies: []string{model}}} {
		s.mu.Lock()
		s.models = []*server{srv}
		s.mu.Unlock()
		agentAPI(t, s, "DELETE", drop, nil, 400)
		s.mu.Lock()
		s.models = nil
		s.mu.Unlock()
	}
	if e := s.set(embeddingSetting, M{"path": ck}); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "DELETE", drop, nil, 400)
	if e := s.set(embeddingSetting, M{}); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(join(ck, "optimizer.safetensors")); e != nil {
		t.Fatal(e)
	}
	run = obj(agentAPI(t, s, "GET", path, nil, 200)["run"])
	if run["can_resume"] == true || run["artifacts_available"] != true || run["artifact_path"] != ck {
		t.Fatal(run)
	}
	if e := os.Remove(model); e != nil {
		t.Fatal(e)
	}
	run = obj(agentAPI(t, s, "GET", path, nil, 200)["run"])
	if run["artifacts_available"] == true || run["artifact_path"] != nil {
		t.Fatal(run)
	}
	if e := os.WriteFile(join(dir, trainingMarker), []byte("other-run"), 0600); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "DELETE", drop, nil, 400)
	if _, e := os.Stat(dir); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "DELETE", path, nil, 200)
	if _, e := os.Stat(dir); e != nil {
		t.Fatal(e)
	}
}

func TestGoMediaTrainingHistory(t *testing.T) {
	s := testService(t)
	id := randomID()
	root, err := s.libraryDefaultDir("fineTunes", true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	name := "my-image-lora"
	if err = root.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	for f, v := range map[string]string{trainingMarker: id, "pytorch_lora_weights.safetensors": "weights"} {
		if err = root.WriteFile(join(name, f), []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir := join(root.Name(), name)
	run := M{"id": id, "job_id": id, "status": "completed", "diffusion": true, "output_dir": dir}
	_, err = s.db.Exec("INSERT INTO bq_train_runs(id,media,started,record,config) VALUES(?,1,0,?,'{}')", id, encode(run))
	if err != nil {
		t.Fatal(err)
	}
	base := "train/diffusion/runs/" + id
	agentAPI(t, s, "PATCH", base, M{"display_name": "风景"}, 200)
	detail := agentAPI(t, s, "GET", base, nil, 200)
	if detail["display_name"] != "风景" || detail["catalog_path"] != join(dir, "pytorch_lora_weights.safetensors") ||
		detail["saved"] != true {
		t.Fatal(detail)
	}
	agentAPI(t, s, "DELETE", base+"?delete_artifacts=true", nil, 200)
	if _, e := os.Stat(dir); !os.IsNotExist(e) {
		t.Fatal(e)
	}
}

func TestGoTrainingDrafterFailure(t *testing.T) {
	s, m := trainingFixture(t)
	s.training.device = "mlx"
	s.training.cards = nil
	m["model_name"] = "draft-fixture"
	m["drafter"] = M{"enabled": true, "strategy": "auto", "epochs": 1, "max_examples": 4, "draft_steps": 2}
	id := str(agentAPI(t, s, "POST", "train/start", m, 200), "job_id")
	waitTrain(t, s, "failed")
	detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
	run := obj(detail["run"])
	draft := obj(run["drafter"])
	if run["model_saved"] != true || draft["status"] != "failed" || run["artifacts_available"] != true ||
		draft["error"] != "draft-error" ||
		run["final_loss"] != 0.75 ||
		draft["loss"] != 1.5 {
		t.Fatal(run)
	}
	agentAPI(
		t,
		s,
		"POST",
		"export/run",
		M{"load": M{"checkpoint_path": run["artifact_path"]}, "lora": M{"save_directory": "retained"}},
		200,
	)
	if files, _ := filepath.Glob(join(str(run, "output_dir"), ".drafter-*")); len(files) > 0 {
		t.Fatal(files)
	}
}
