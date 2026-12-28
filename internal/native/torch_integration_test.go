package native

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

// Run one real optimizer step for each objective on the CPU. Use random
// weights in an offline temporary workspace, never a Hub or user model.
func TestTorchTrainingObjectives(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in CPU PyTorch/TRL objective checks")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	// Exercise both an absolute selection and an offline Hub ID. No network
	// access is needed to locate the base after saving the PEFT adapter.
	rev := strings.Repeat("a", 40)
	cache := join(root, "huggingface", "hub", "models--fixture--tiny-llama")
	if err := os.MkdirAll(join(cache, "refs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(cache, "refs", "main"), []byte(rev), 0600); err != nil {
		t.Fatal(err)
	}
	model := join(cache, "snapshots", rev)
	cmd := exec.CommandContext(
		t.Context(),
		cfg.Python,
		"-IB",
		filepath.Join("..", "..", "scripts", "tiny_model.py"),
		model,
	)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	s.training.device = "cpu"
	data := filepath.Join(root, "training.jsonl")
	var records strings.Builder
	for i := range 16 {
		row := M{
			"prompt":     "What color? ",
			"chosen":     "blue",
			"rejected":   "red",
			"answer":     "blue",
			"completion": "blue",
			"label":      i%2 == 0,
			"text":       fmt.Sprintf("The color of item %d is blue", i),
		}
		records.WriteString(encode(row) + "\n")
	}
	if e = os.WriteFile(data, []byte(records.String()), 0600); e != nil {
		t.Fatal(e)
	}
	s.AllowDatasetFile(data)
	for _, target := range []string{"sft", "full", "cpt", "dpo", "orpo", "kto", "grpo", "ddp"} {
		t.Run(target, func(t *testing.T) {
			body := M{
				"model_name":             model,
				"max_steps":              1,
				"learning_rate":          "2e-4",
				"max_seq_length":         128,
				"batch_size":             2,
				"lora_r":                 4,
				"lora_alpha":             8,
				"local_datasets":         []string{data},
				"save_steps":             1,
				"gradient_checkpointing": "unsloth",
				"train_on_completions":   true,
			}
			switch target {
			case "ddp":
				if cpuRankLimit() < 2 {
					t.Skip("needs two CPU ranks")
				}
				body["parallel_mode"] = "ddp"
				body["cpu_processes"] = 2
			case "sft":
				body["loraplus_lr_ratio"] = 4
				body["model_name"] = "fixture/tiny-llama"
			case "full":
				body["training_type"] = "Full Finetuning"
				body["use_lora"] = false
			case "cpt":
				body["training_type"] = "Continued Pretraining"
				body["format_type"] = "raw"
			case "grpo":
				body["grpo"] = M{
					"num_generations":       2,
					"max_completion_length": 8,
					"rewards":               []M{{"type": "length_penalty", "target_chars": 4}},
				}
				fallthrough
			default:
				body["rl_method"] = target
			}
			id := str(agentAPI(t, s, "POST", "train/start", body, 200), "job_id")
			for deadline := time.Now().Add(90 * time.Second); s.trainingBusy(); {
				if time.Now().After(deadline) {
					t.Fatal("training timed out")
				}
				time.Sleep(100 * time.Millisecond)
			}
			detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
			run := obj(detail["run"])
			if run["status"] != "completed" || run["can_resume"] != true || num(run, "final_step") != 1 ||
				run["final_loss"] == nil {
				t.Fatal(run)
			}
			if run["artifacts_available"] != true || run["artifact_path"] != run["output_dir"] {
				t.Fatal(run)
			}
			if target == "sft" {
				for _, k := range []string{"output_dir", "checkpoint_path"} {
					base, engine := (weight{format: "adapter", path: str(run, k)}).adapterBase()
					pinned, err := os.Stat(base)
					want, _ := os.Stat(model)
					if err != nil || !os.SameFile(pinned, want) || engine != "transformers" {
						t.Fatalf("adapter %s uses %q via %q", k, base, engine)
					}
				}
			}
			if target == "ddp" {
				if num(run, "world_size") != 2 || len(list(obj(detail["metrics"])["loss"])) != 1 {
					t.Fatal(detail)
				}
				for rank := range 2 {
					file := join(str(run, "checkpoint_path"), fmt.Sprintf("rng_state_%d.pth", rank))
					if !nonemptyWeight(file) {
						t.Fatalf("missing state for rank %d in %s", rank, file)
					}
				}
				body["max_steps"] = 2
				body["resume_from_checkpoint"] = run["checkpoint_path"]
				id = str(agentAPI(t, s, "POST", "train/start", body, 200), "job_id")
				for deadline := time.Now().Add(90 * time.Second); s.trainingBusy(); {
					if time.Now().After(deadline) {
						t.Fatal("DDP resume timed out")
					}
					time.Sleep(100 * time.Millisecond)
				}
				detail = agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
				if obj(detail["run"])["status"] != "completed" || encode(obj(detail["metrics"])["steps"]) != "[2]" {
					t.Fatal(detail)
				}
				t.Logf("DDP restored both ranks at step 2 · loss %v", obj(detail["run"])["final_loss"])
			}
			t.Logf("step 1 loss %v", run["final_loss"])
		})
	}
}

// Exercise image training, preview, resume, catalog discovery and local export
// with a randomly initialized miniature SD pipeline and one synthetic sample.
func TestTorchDiffusionTraining(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in Diffusers integration check")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	model := filepath.Join(root, "tiny-sd")
	cmd := exec.CommandContext(t.Context(), cfg.Python, "-IB", filepath.Join("..", "..", "scripts", "tiny_sd.py"), model)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	s.training.device = "cpu"
	body := M{
		"model_family":           "sd15",
		"train_steps":            2,
		"base_model":             model,
		"data_dir":               filepath.Join(model, "samples"),
		"resolution":             64,
		"learning_rate":          0.001,
		"lora_rank":              2,
		"train_batch_size":       2,
		"bucketing":              true,
		"gradient_checkpointing": true,
		"snr_gamma":              5,
		"sample_every":           2,
		"sample_prompts":         []string{"a"},
		"output_dir":             "demo-lora",
	}
	train := func(steps int) M {
		t.Helper()
		id := str(agentAPI(t, s, "POST", "train/diffusion/start", body, 200), "job_id")
		for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
			if time.Now().After(deadline) {
				t.Fatal("timeout")
			}
			time.Sleep(100 * time.Millisecond)
		}
		run := agentAPI(t, s, "GET", "train/diffusion/runs/"+id, nil, 200)
		if run["status"] != "completed" || run["can_resume"] != true || num(run, "step") != steps ||
			run["final_loss"] == nil ||
			str(run, "lora_path") == "" {
			t.Fatal(run)
		}
		t.Logf("step %d loss %v", steps, run["final_loss"])
		return run
	}
	first := train(2)
	if len(list(first["samples"])) != 1 {
		t.Fatal("sample missing")
	}
	sample := obj(list(first["samples"])[0])
	req := httptest.NewRequest(
		"GET",
		"/api/train/diffusion/runs/"+str(first, "id")+"/sample?path="+str(sample, "path"),
		nil,
	)
	w := httptest.NewRecorder()
	if !s.Handle(w, req) || w.Code != 200 || !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatal(w.Code)
	}
	body["resume_from_checkpoint"] = first["checkpoint_path"]
	body["train_steps"] = 3
	body["output_dir"] = "demo-resume"
	second := train(3)
	if second["output_dir"] == first["output_dir"] {
		t.Fatal("overwrote parent")
	}
	if len(list(agentAPI(t, s, "GET", "models/diffusion-loras", nil, 200)["loras"])) < 2 {
		t.Fatal("adapter catalog incomplete")
	}
	exported := agentAPI(
		t,
		s,
		"POST",
		"export/export/diffusion-lora",
		M{"lora_id": second["lora_path"], "save_directory": "final"},
		200,
	)
	if _, e := os.Stat(join(str(obj(exported["details"]), "output_path"), "pytorch_lora_weights.safetensors")); e != nil {
		t.Fatal(exported, e)
	}
	delete(body, "resume_from_checkpoint")
	body["base_model"] = join(model, "xl")
	body["model_family"] = "sdxl"
	body["output_dir"] = "demo-xl"
	body["train_steps"] = 1
	body["sample_every"] = 0
	xl := train(1)
	if xl["family"] != "sdxl" {
		t.Fatal(xl)
	}

}

func TestTorchTrainingModalities(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in multimodal training check")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(
		t.Context(),
		cfg.Python,
		"-IB",
		filepath.Join("..", "..", "scripts", "tiny_modalities.py"),
		root,
	)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	s.training.device = "cpu"
	var exported []string
	for _, mode := range []string{"decision", "embedding", "audio", "vision", "video"} {
		t.Run(mode, func(t *testing.T) {
			model := join(root, mode)
			path := join(model, "train.jsonl")
			s.AllowDatasetFile(path)
			flag := map[string]string{"decision": "is_decision", "embedding": "is_embedding", "audio": "is_dataset_audio", "vision": "is_dataset_image", "video": "is_dataset_image"}[mode]
			body := M{
				flag:                     true,
				"train_on_completions":   mode == "vision" || mode == "video",
				"model_name":             model,
				"local_datasets":         []string{path},
				"max_steps":              1,
				"learning_rate":          "2e-4",
				"max_seq_length":         128,
				"batch_size":             2,
				"lora_r":                 4,
				"lora_alpha":             8,
				"save_steps":             1,
				"gradient_checkpointing": "unsloth",
			}
			id := str(agentAPI(t, s, "POST", "train/start", body, 200), "job_id")
			for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
				if time.Now().After(deadline) {
					t.Fatal("timeout")
				}
				time.Sleep(100 * time.Millisecond)
			}
			detail := agentAPI(t, s, "GET", "train/runs/"+id, nil, 200)
			run := obj(detail["run"])
			if run["status"] != "completed" || run["can_resume"] != true || num(run, "final_step") != 1 ||
				run["final_loss"] == nil {
				t.Fatal(run)
			}
			t.Logf("step 1 loss %v", run["final_loss"])
			if mode == "embedding" {
				checkTrainedEmbedding(t, s, str(run, "output_dir"))
			}
			dest := "export-" + mode
			agentAPI(
				t,
				s,
				"POST",
				"export/run",
				M{
					"load":   M{"checkpoint_path": run["output_dir"]},
					"lora":   M{"save_directory": dest, "adapter_format": "peft"},
					"merged": []M{{"save_directory": "merged-" + mode}},
				},
				200,
			)
			directory := join(s.workspaceLocation("exports"), dest)
			if _, e := os.Stat(join(directory, "adapter_model.safetensors")); e != nil {
				t.Fatal(e)
			}
			if _, e := os.Stat(join(directory, "model.safetensors")); !os.IsNotExist(e) {
				t.Fatal("adapter export unexpectedly contains full weights")
			}
			exported = append(exported, mode)
		})
	}
	if len(exported) > 0 {
		args := []string{
			"-IB",
			filepath.Join("..", "..", "scripts", "tiny_modalities.py"),
			root,
			s.workspaceLocation("exports"),
		}
		cmd := exec.CommandContext(t.Context(), cfg.Python, append(args, exported...)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(err, string(b))
		}
		t.Log("已重新加载合并模型，比较各层权重和处理器", exported)
	}
}

func TestTorchFlowTraining(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("opt-in image and video flow matching check")
	}
	root := t.TempDir()
	cfg := hostenv.Config{Python: hostenv.Interpreter(root, hostenv.Config{})}
	if cfg.Python == "" {
		t.Fatal("set BQTRAIN_PYTHON")
	}
	t.Setenv("HF_HUB_OFFLINE", "1")
	cmd := exec.CommandContext(
		t.Context(),
		cfg.Python,
		"-IB",
		filepath.Join("..", "..", "scripts", "tiny_flow.py"),
		root,
		"extended",
	)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	s, e := New(t.Context(), root, cfg, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	renderDevice, canRenderVideo := s.training.device, s.checkVideoDevice() == nil
	s.training.device = "cpu"
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	form.WriteField("name", "samples")
	form.WriteField("create_only", "true")
	for _, name := range []string{"tiny.mp4", "tiny.txt", "blue.png", "blue.txt"} {
		f, e := form.CreateFormFile("files", name)
		if e != nil {
			t.Fatal(e)
		}
		b, e := os.ReadFile(join(root, "samples", name))
		if e != nil {
			t.Fatal(e)
		}
		f.Write(b)
	}
	form.Close()
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "/api/train/diffusion/dataset", &body)
	r.Header.Set("Content-Type", form.FormDataContentType())
	if !s.Handle(w, r) || w.Code != 200 || !strings.Contains(w.Body.String(), `"clip_count":1`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, family := range []string{"wan", "flux", "sd3", "wan2.2-ti2v-5b", "flux.2-klein", "z-image", "ddp"} {
		t.Run(family, func(t *testing.T) {
			payload := M{
				"base_model":             join(root, family),
				"model_family":           family,
				"data_dir":               "samples",
				"num_frames":             5,
				"resolution":             64,
				"lora_rank":              2,
				"train_batch_size":       1,
				"learning_rate":          .001,
				"ema_decay":              .8,
				"gradient_checkpointing": true,
			}
			preview := family == "wan2.2-ti2v-5b" || family == "z-image" || family == "flux.2-klein"
			if family == "ddp" {
				payload["model_family"] = "flux"
				payload["base_model"] = join(root, "flux")
				payload["parallel_mode"] = "ddp"
				payload["cpu_processes"] = 2
			}
			if preview {
				payload["sample_every"] = 1
				payload["sample_prompts"] = []string{"blue square"}
				payload["cache_latents"] = true
			}
			for step := 1; step <= 2; step++ {
				payload["train_steps"] = step
				id := str(agentAPI(t, s, "POST", "train/diffusion/start", payload, 200), "job_id")
				for deadline := time.Now().Add(2 * time.Minute); s.trainingBusy(); {
					if time.Now().After(deadline) {
						t.Fatal("timeout")
					}
					time.Sleep(100 * time.Millisecond)
				}
				run := agentAPI(t, s, "GET", "train/diffusion/runs/"+id, nil, 200)
				if run["status"] != "completed" || num(run, "step") != step || run["final_loss"] == nil ||
					run["can_resume"] != true {
					t.Fatal(run)
				}
				if len(list(obj(run["metric_history"])["steps"])) != 1 {
					t.Fatal("earlier step repeated", run)
				}
				if preview {
					video := family == "wan2.2-ti2v-5b"
					if step == 2 && (!video || canRenderVideo) {
						api := imageAPI
						if video {
							s.training.device = renderDevice
							defer func() { s.training.device = "cpu" }()
							api = videoAPI
						}
						adapters := []M{{"id": run["lora_path"], "weight": 0.8}}
						load := M{"model_path": payload["base_model"], "loras": adapters, "engine": "diffusers"}
						plan := mediaResponse(t, s, "POST", api+"download-plan", load)
						if num(plan, "required_bytes") < 100 || num(plan, "total_bytes") != 0 {
							t.Fatal(plan)
						}
						status := mediaResponse(t, s, "POST", api+"load", load)
						if status["engine"] != "diffusers" || status["loaded"] != true {
							t.Fatal(status)
						}
						data := M{
							"width":      64,
							"height":     64,
							"num_frames": 5,
							"fps":        12,
							"steps":      3,
							"prompt":     "blue square",
							"loras":      adapters,
							"seed":       9,
						}
						if api == videoAPI {
							data["first_frame"] = testShape(t)
							data["flow_shift"] = 1.2
						}
						response := mediaResponse(t, s, "POST", api+"generate", data)
						if api == videoAPI {
							deadline := time.Now().Add(90 * time.Second)
							id := str(response, "video_id")
							for response["video"] == nil && id != "" && time.Now().Before(deadline) {
								time.Sleep(100 * time.Millisecond)
								response = mediaResponse(t, s, "GET", api+"generate-progress?video_id="+id, nil)
								if response["active"] != true {
									break
								}
							}
							if num(obj(response["video"]), "num_frames") != 5 {
								t.Fatal(response)
							}
						} else if len(list(response["images"])) != 1 {
							t.Fatal(response)
						}
					}
					samples := list(run["samples"])
					if len(samples) != 1 {
						t.Fatalf("missing sample %v", run)
					}
					name := str(obj(samples[0]), "path")
					req := httptest.NewRequest(
						"GET",
						"/api/train/diffusion/runs/"+id+"/sample?path="+url.QueryEscape(name),
						nil,
					)
					w := httptest.NewRecorder()
					if !s.Handle(w, req) || w.Code != 200 || w.Body.Len() < 32 {
						t.Fatal(w.Code, w.Body.Len())
					}
					if family == "wan2.2-ti2v-5b" {
						if !validClip(w.Body, name) {
							t.Fatal("invalid preview clip")
						}
					} else if !bytes.HasPrefix(w.Body.Bytes(), []byte("\x89PNG")) {
						t.Fatal("invalid preview image")
					}
				}
				t.Logf("step %d loss %v", step, run["final_loss"])
				payload["resume_from_checkpoint"] = run["checkpoint_path"]
			}
		})
	}
}

func checkTrainedEmbedding(t *testing.T, s *Service, path string) {
	t.Helper()
	const endpoint = "settings/embedding-model"
	plan := agentAPI(t, s, "GET", endpoint+"/resolve?model="+url.QueryEscape(path), nil, 200)
	if plan["is_adapter"] != true || plan["local"] != true || s.encoderID() != "" {
		t.Fatal(plan)
	}
	current := agentAPI(t, s, "PUT", endpoint, M{"path": path, "device": "cpu"}, 200)
	if current["loaded"] != true || num(current, "dimensions") != 64 {
		t.Fatal(current)
	}
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	defer s.stopAPI()
	public := func(key, format string, status int) M {
		t.Helper()
		payload := M{"input": []string{"blue", "car"}, "model": current["id"], "encoding_format": format}
		req, e := http.NewRequestWithContext(
			t.Context(),
			"POST",
			"http://"+s.public.Addr+"/v1/embeddings",
			strings.NewReader(encode(payload)),
		)
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		var reply M
		if json.NewDecoder(res.Body).Decode(&reply) != nil || res.StatusCode != status {
			t.Fatal(res.StatusCode, reply)
		}
		return reply
	}
	if reply := public(key, "float", 200); len(list(reply["data"])) != 2 ||
		len(list(obj(list(reply["data"])[0])["embedding"])) != 64 ||
		num(obj(reply["usage"]), "prompt_tokens") == 0 {
		t.Fatal(reply)
	}
	client := agentAPI(
		t,
		s,
		"POST",
		"auth/api-keys",
		M{"access": "inference", "models": []string{"different"}, "name": "limited"},
		200,
	)
	public(str(client, "key"), "float", 404)
	agentAPI(
		t,
		s,
		"PATCH",
		fmt.Sprintf("auth/api-keys/%d", num(client, "id")),
		M{"access": "inference", "models": []any{current["id"]}, "name": "permitted"},
		200,
	)
	if reply := public(str(client, "key"), "base64", 200); str(obj(list(reply["data"])[0]), "embedding") == "" {
		t.Fatal(reply)
	}
	id := str(agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "documents"}, 200), "id")
	agentUpload(t, s, "knowledge-bases/"+id, "sample.txt", "blue sky", 200)
	if v := agentAPI(t, s, "GET", "rag/reembed", nil, 200); num(v, "staleDocuments") != 1 {
		t.Fatal(v)
	}
	// More than one index page, without relying on an external service.
	_, err := s.db.Exec(`WITH RECURSIVE ids(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM ids WHERE n<69)
		INSERT INTO bq_chunks SELECT 'extra-' || n,doc,'other',zeroblob(0) FROM ids CROSS JOIN (SELECT doc FROM bq_chunks LIMIT 1)`)
	if err != nil {
		t.Fatal(err)
	}
	agentAPI(t, s, "POST", "rag/reembed", M{}, 200)
	for limit := time.Now().Add(10 * time.Second); ; {
		status := agentAPI(t, s, "GET", "rag/reembed", nil, 200)
		job := obj(status["job"])
		if job["status"] == "completed" && num(status, "staleDocuments") == 0 {
			if num(job, "total") != 70 || num(job, "done") != 70 {
				t.Fatal(job)
			}
			break
		}
		if job["status"] != "running" || time.Now().After(limit) {
			t.Fatal(status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err = s.db.Exec("DELETE FROM bq_chunks WHERE id LIKE 'extra-%'"); err != nil {
		t.Fatal(err)
	}
	refs := list(agentAPI(t, s, "POST", "rag/search", M{"query": "blue sky", "kb_id": id}, 200)["results"])
	if len(refs) != 1 || obj(refs[0])["score"].(float64) < 0.99 || obj(refs[0])["semantic"] != nil {
		t.Fatal(refs)
	}
	agentAPI(t, s, "POST", endpoint+"/unload", M{}, 200)
	public(key, "float", 404)
	if s.encoderID() != "" {
		t.Fatal("worker left running")
	}
	if v := agentAPI(t, s, "DELETE", endpoint, nil, 200); v["backend"] != "native" {
		t.Fatal(v)
	}
}
