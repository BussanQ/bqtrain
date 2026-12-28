package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (s *Service) trainingHealth() M {
	py := s.TrainingPython()
	st, e := os.Stat(py)
	ready := e == nil && st.Mode().IsRegular()
	return M{
		"status":             "ok",
		"native":             true,
		"hub_source":         s.source(),
		"device_type":        s.training.device,
		"hardware_detecting": false,
		"cpu_training":       ready && s.training.device == "cpu",
		"chat_only":          !ready,
		"chat_only_hint":     "请在运行环境安装训练依赖，或指定已安装训练库的 Python。训练记录可直接查看。",
	}
}
func (s *Service) trainingSetup(r *http.Request, route string, m M) (any, error) {
	t := &s.training
	switch r.Method + " " + route {
	case "POST config/convert":
		return trainingPreset(m)
	case "POST decision/score":
		return s.scoreDecision(r.Context(), m)
	case "POST runtime":
		select {
		case t.preview <- struct{}{}:
			defer func() { <-t.preview }()
		default:
			return nil, errors.New("正在检查环境或预览分词")
		}
		ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		return s.runWorker(ctx, "runtime", M{}, nil, nil)
	case "GET hardware", "GET hardware/visible":
		system, e := s.system("system/hardware", 0)
		if e != nil {
			return nil, e
		}
		v := obj(system)
		v["available"] = true
		return v, nil
	case "GET parallel/capabilities":
		return t.capabilities(), nil
	case "POST parallel/plan":
		return t.plan(m)
	case "GET offload":
		t.Lock()
		defer t.Unlock()
		if j := t.jobs[0]; j != nil && j.active && j.offload != nil && j.phase != "training_drafter" {
			return j.offloadSnapshot(), nil
		}
		return M{"active": false}, nil
	case "GET drafter-capability":
		return s.drafterCapability(r)
	case "POST token-preview":
		for _, key := range []string{"_splits", "s3_config", "local_datasets", "local_eval_datasets", "hf_dataset", "hf_token"} {
			delete(m, key)
		}
		if str(m, "model_name") == "" {
			return nil, errors.New("请先选择模型")
		}
		if e := s.resolveTrainingModel(m); e != nil {
			return nil, e
		}
		if str(m, "text") == "" {
			name := str(m, "dataset_name")
			if filepath.IsAbs(name) {
				m["local_datasets"] = []any{name}
			} else {
				m["hf_dataset"] = name
			}
			if e := s.validateTrainingData(r.Context(), m); e != nil {
				return nil, e
			}
		}
		if e := s.trainingCode(m); e != nil {
			return nil, e
		}
		m["hf_token"] = r.Header.Get("X-HF-Token")
		select {
		case t.preview <- struct{}{}:
			defer func() { <-t.preview }()
		default:
			return nil, errors.New("正在生成分词预览")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		stop := context.AfterFunc(s.ctx, cancel)
		defer stop()
		return s.runWorker(ctx, "preview", m, nil, nil)
	}
	return nil, pass
}

var trainingBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func (s *Service) validateTrainingData(ctx context.Context, m M) error {
	local := list(m["local_datasets"])
	repo := str(m, "hf_dataset")
	sources := 0
	if len(local) > 0 {
		sources++
	}
	if repo != "" {
		if !validTrainingRepo(repo) {
			return errors.New("无效的 Hub 数据集标识")
		}
		sources++
	}
	if s3 := obj(m["s3_config"]); len(s3) > 0 {
		bucket := str(s3, "bucket")
		if !trainingBucket.MatchString(bucket) || strings.Contains(bucket, "..") {
			return errors.New("无效的 S3 存储桶")
		}
		if value, exists := s3["prefix"]; exists {
			if prefix, ok := value.(string); !ok || len(prefix) > 1024 || strings.ContainsRune(prefix, 0) {
				return errors.New("无效的 S3 路径前缀")
			}
		}
		if role, exists := s3["use_iam_role"]; exists && role != true {
			if role != false || strings.TrimSpace(str(s3, "access_key_id")) == "" ||
				strings.TrimSpace(str(s3, "secret_access_key")) == "" {
				return errors.New("请填写完整的 S3 密钥对，或使用 IAM 角色")
			}
		}
		sources++
	}
	if sources > 1 ||
		repo == "" &&
			(str(m, "dataset_local_path") != "" || str(m, "eval_split") != "" || m["dataset_streaming"] == true) {
		return errors.New("请只选择一个有效的训练数据源")
	}
	if m["dataset_streaming"] == true && num(m, "max_steps") < 1 {
		return errors.New("流式训练需要指定总步数")
	}
	if sources == 0 {
		return errors.New("请指定已导入的数据集、Hub 仓库或 S3 数据")
	}
	for _, key := range []string{"local_datasets", "local_eval_datasets"} {
		for _, item := range list(m[key]) {
			name, _ := item.(string)
			if e := s.localDataset(ctx, newDatasetRows(1, false), name); e != nil {
				return fmt.Errorf("训练数据不可读：%w", e)
			}
		}
	}
	// Resolve the same validated files as the dataset viewer. A pinned
	// snapshot must not fall back to another split or a remote repository.
	delete(m, "_splits")
	if dir := str(m, "dataset_local_path"); dir != "" {
		req, _ := http.NewRequestWithContext(ctx, "GET", "/", nil)
		h, e := s.openDatasetRepository(req, datasetSelection{name: str(m, "hf_dataset"), cache: dir, localOnly: true})
		if e != nil {
			return fmt.Errorf("数据缓存不可用：%w", e)
		}
		defer h.close()
		splits, e := h.splits(ctx)
		if e != nil {
			return e
		}
		files := M{}
		for _, key := range []string{"train_split", "eval_split"} {
			split := str(m, key)
			if key == "eval_split" && split == "" {
				continue
			}
			part, e := selectDatasetSplit(splits, str(m, "subset"), split)
			if e != nil {
				return e
			}
			paths := []string{}
			for _, f := range part.files {
				file, e := h.cache.open(f.Name)
				if e != nil {
					return e
				}
				file.Close()
				paths = append(paths, join(h.cache.dir.Name(), h.cache.snapshot, f.Name))
			}
			if len(paths) == 0 {
				return errors.New("选择的训练分片没有本机文件")
			}
			files[key] = paths
		}
		m["_splits"] = files
	}
	return nil
}
func (s *Service) validateTraining(ctx context.Context, kind int, m M) error {
	if s.trainingHealth()["chat_only"] == true {
		return errors.New("请在运行环境配置训练 Python")
	}
	if kind == 1 {
		if err := s.checkCode(m, str(m, "base_model")); err != nil {
			return err
		}
	} else if e := s.trainingCode(m); e != nil {
		return e
	}
	plan, e := s.training.plan(m)
	if e != nil {
		return e
	}
	m["_plan"] = plan
	m["gpu_ids"] = plan["gpu_ids"]
	m["parallel_mode"] = plan["mode"]
	m["world_size"] = plan["world_size"]
	m["parallel_spec"] = plan["spec"]
	m["data_parallel_size"] = plan["data_parallel_size"]
	if kind == 1 {
		if plan["mode"] != "single" && plan["mode"] != "ddp" {
			return errors.New("扩散训练可选择单设备或 DDP")
		}
		m["num_gpus"] = plan["world_size"]
	}
	rate, e := strconv.ParseFloat(fmt.Sprint(m["learning_rate"]), 64)
	if e != nil || !(rate > 0 && rate < 1) {
		return errors.New("请填写 0 和 1 之间的学习率")
	}
	batch, steps, model, rank := "batch_size", "max_steps", "model_name", "lora_r"
	if kind == 1 {
		batch, steps, model, rank = "train_batch_size", "train_steps", "base_model", "lora_rank"
	}
	if strings.TrimSpace(str(m, model)) == "" {
		return errors.New("缺少基础模型")
	}
	if num(m, steps) <= 0 && num(m, "num_epochs") <= 0 {
		return errors.New("请指定训练步数或轮数")
	}
	bounds := map[string]int{
		steps:                         1000000,
		"num_epochs":                  1000,
		batch:                         4096,
		"gradient_accumulation_steps": 4096,
		"max_seq_length":              2000000,
		rank:                          16384,
		"save_steps":                  1000000,
		"save_total_limit":            100,
	}
	for k, hi := range bounds {
		if m[k] == nil {
			continue
		}
		v, ok := m[k].(float64)
		if !ok || v < 0 || v > float64(hi) || math.Trunc(v) != v ||
			v == 0 && (k == batch || k == "gradient_accumulation_steps" || k == rank || k == "max_seq_length") {
			return fmt.Errorf("训练参数 %s 超出范围", k)
		}
	}
	if e := validateTrainingOptions(kind, m, s.training.backend(m)); e != nil {
		return e
	}
	if kind == 1 {
		if err := s.validateDiffusion(m); err != nil {
			return err
		}
		plan["backend"] = s.training.backend(m)
		return nil
	}
	if e := s.resolveTrainingModel(m); e != nil {
		return e
	}
	if err := s.validateDecision(m); err != nil {
		return err
	}
	if s.training.backend(m) != "cuda" &&
		(str(m, "qat_scheme") != "" || str(m, "lora_base_precision") != "" && str(m, "lora_base_precision") != "default" || str(m, "full_finetuning_precision") != "" && str(m, "full_finetuning_precision") != "default") {
		return errors.New("该精度或量化感知训练需要受支持的 CUDA 设备")
	}
	if s.training.backend(m) == "mlx" && (m["use_pissa"] == true || m["use_loftq"] == true) {
		return errors.New("MLX 不支持 PiSSA 或 LoftQ")
	}
	if s.training.backend(m) == "cpu" {
		m["load_in_4bit"] = false
		switch str(m, "optim") {
		case "", "adamw", "adamw_8bit", "adamw_torch_fused":
			m["optim"] = "adamw_torch"
		case "adamw_torch", "adafactor", "sgd":
		default:
			return errors.New("CPU 训练支持 adamw_torch、adafactor 或 sgd")
		}
	}
	switch str(m, "rl_method") {
	case "":
	case "dpo", "orpo", "kto", "grpo":
		if m["is_dataset_image"] == true || m["is_dataset_audio"] == true || m["is_decision"] == true ||
			m["is_embedding"] == true {
			return errors.New("偏好训练需要文本数据")
		}

	default:
		return errors.New("无效的训练目标")
	}
	if e := s.validateDrafter(m); e != nil {
		return e
	}
	if e := s.validateTrainingData(ctx, m); e != nil {
		return e
	}
	return s.verifyTrainingRequest(ctx, m)
}

func (s *Service) trainingHubConfig(r *http.Request, id string) (M, error) {
	origin, e := s.trainingHubOrigin(r, id, false)
	if e != nil {
		return nil, e
	}
	return origin.trainingConfig(r.Context())
}
func (origin modelOrigin) trainingConfig(parent context.Context) (M, error) {
	var cfg M
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	res, e := hfGet(ctx, origin.endpoint, "/"+origin.repo+"/resolve/main/config.json", origin.token, 0)
	if e != nil {
		return nil, errors.New("读取模型配置失败，请检查网络或使用本机模型")
	}
	defer res.Body.Close()
	if res.StatusCode == 200 {
		_ = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&cfg)
	}
	if cfg == nil {
		return nil, errors.New("未找到可读的模型配置")
	}
	return cfg, nil
}

func (s *Service) trainingModel(r *http.Request, p string, m M) (M, error) {
	id := strings.TrimPrefix(p, "models/config/")
	local := r.URL.Query().Get("local_path")
	if p == "models/remote-code-scan" {
		id = str(m, "model_name")
		local = str(m, "model_local_path")
		if token := str(m, "hf_token"); token != "" {
			r.Header.Set("X-HF-Token", token)
		}
	}
	if local == "" && filepath.IsAbs(id) {
		local = id
	}
	if p == "models/remote-code-scan" {
		source := id
		if local != "" {
			source = local
		}
		return s.inspectModelCode(r, source)
	}
	var cfg M
	var size int64
	if gguf(local) {
		if info, e := os.Stat(local); e == nil && info.Mode().IsRegular() {
			return M{
				"training_gguf_file":         filepath.Base(local),
				"training_gguf_quant":        quant(local),
				"model_type":                 "GGUF",
				"model_size_bytes":           info.Size(),
				"requires_trust_remote_code": false,
				"config": M{
					"training": M{"batch_size": 1, "max_seq_length": 2048, "gradient_accumulation_steps": 4},
				},
			}, nil
		}
	}
	if local != "" {
		if !filepath.IsAbs(local) {
			return nil, errors.New("请指定完整的模型目录")
		}
		cfg = configAt(join(local, "config.json"))
		if layaCheckpoint(local) {
			cfg = configAt(join(local, "encoder", "config.json"))
		}
		if cfg == nil {
			cfg = configAt(join(local, "adapter_config.json"))
		}
		entries, _ := os.ReadDir(local)
		for _, entry := range entries {
			if strings.HasSuffix(entry.Name(), ".safetensors") {
				if info, e := entry.Info(); e == nil {
					size += info.Size()
				}
			}
		}
	} else {
		origin, err := s.trainingHubOrigin(r, id, false)
		if err != nil {
			return nil, err
		}
		id = origin.repo
		cfg, err = origin.trainingConfig(r.Context())
		if err != nil {
			return nil, err
		}
	}
	if cfg == nil {
		return nil, errors.New("未找到可读的模型配置")
	}
	custom := len(obj(cfg["auto_map"])) > 0
	text := textConfig(cfg)
	seq := num(text, "max_position_embeddings")
	if seq == 0 {
		seq = 2048
	}
	report := M{
		"requires_trust_remote_code": custom,
		"model_type":                 text["model_type"],
		"num_hidden_layers":          text["num_hidden_layers"],
		"model_size_bytes":           size,
		"memory":                     trainingFootprint(trainingParameterCount(text)),
		"max_position_embeddings":    seq,
		"is_vision":                  cfg["vision_config"] != nil,
		"is_audio":                   cfg["audio_config"] != nil,
		"is_lora":                    cfg["peft_type"] != nil,
		"base_model":                 cfg["base_model_name_or_path"],
		"config": M{
			"training": M{
				"max_seq_length":              min(seq, 2048),
				"batch_size":                  1,
				"gradient_accumulation_steps": 4,
				"learning_rate":               "2e-4",
			},
			"lora": M{"lora_r": 16, "lora_alpha": 16},
		},
	}
	if local == "" {
		report["repo_id"] = id
	} else {
		if layaCheckpoint(local) {
			report["is_decision"] = true
			report["decision_layout"] = "laya"
		}
		if data := configAt(join(local, "unsloth_decision_config.json")); data != nil {
			report["is_decision"], report["decision_layout"] = true, data["layout"]
		}
		if len(smallFile(join(local, "modules.json"))) > 0 {
			report["is_embedding"] = true
		}
	}
	return report, nil
}

// Pass one unambiguous GGUF filename to Unsloth. A local cache selection is
// pinned to that folder, even if a Hub model with the same name exists.
func (s *Service) resolveTrainingModel(m M) error {
	delete(m, "_gguf_file")
	delete(m, "_gguf_dir")
	path := str(m, "model_local_path")
	if path == "" {
		path = str(m, "model_name")
	} else if !filepath.IsAbs(path) {
		return errors.New("请选择完整的模型缓存目录")
	}
	if !trainingSourceID(path) || strings.ContainsAny(path, "\x00\r\n") || strings.Contains(path, "://") {
		return errors.New("请提供本机模型路径或 Hub 模型 ID")
	}
	variant := str(m, "gguf_variant")
	if !gguf(path) && str(m, "model_format") != "gguf" && variant == "" &&
		!strings.HasSuffix(strings.ToLower(path), "-gguf") {
		return nil
	}
	if s.training.device != "cuda" || m["is_dataset_image"] == true || m["is_dataset_audio"] == true ||
		m["is_embedding"] == true ||
		m["is_decision"] == true {
		return errors.New("GGUF 训练需要 CUDA 和 Unsloth 文本模型，请改选 Safetensors 基座")
	}
	if obj(m["grpo"])["use_vllm"] == true {
		return errors.New("GGUF 训练不支持 vLLM 生成")
	}
	if !filepath.IsAbs(path) {
		if !validRepo(path) {
			return errors.New("GGUF 仓库需要 owner/model 格式")
		}
		if variant != "" && !safeFile(variant) {
			return errors.New("无效的 GGUF 文件名或量化版本")
		}
		m["_gguf_dir"] = path
		return nil
	}
	if gguf(path) {
		if info, e := os.Stat(path); e != nil || !info.Mode().IsRegular() {
			return errors.New("找不到本机 GGUF 权重文件")
		}
		if shards.MatchString(path) {
			return errors.New("请选择单文件 GGUF 基座")
		}
		m["_gguf_dir"], m["_gguf_file"] = filepath.Dir(path), filepath.Base(path)
		return nil
	}
	files, e := os.ReadDir(path)
	if e != nil {
		return e
	}
	var choices []string
	for _, file := range files {
		name := file.Name()
		if file.IsDir() || !gguf(name) || companion(name) != "" || shards.MatchString(name) {
			continue
		}
		if variant == "" || strings.EqualFold(name, variant) || strings.EqualFold(quant(name), variant) {
			choices = append(choices, name)
		}
	}
	if len(choices) != 1 {
		return errors.New("请指定一个确切的 GGUF 文件或量化版本")
	}
	m["_gguf_dir"], m["_gguf_file"] = path, choices[0]
	return nil
}

func (s *Service) validateDecision(m M) error {
	if m["is_decision"] != true {
		return nil
	}
	if part := str(m, "model_subfolder"); part != "" &&
		(!filepath.IsLocal(part) || filepath.Clean(part) != part || strings.ContainsAny(part, "\\:")) {
		return errors.New("决策模型子目录无效")
	}
	head := str(m, "decision_head")
	switch head {
	case "":
		return nil
	case "clef":
	case "laya":
		root := str(m, "model_local_path")
		if root == "" {
			root = str(m, "model_name")
		}
		if filepath.IsAbs(root) && !layaCheckpoint(join(root, str(m, "model_subfolder"))) {
			return errors.New("请指定包含 encoder、tokenizer 和权重的 Laya 模型目录")
		}
		m["load_in_4bit"] = false
	case "d1":
		if s.training.device != "mlx" {
			return errors.New("d1 需要 Apple Silicon")
		}
	case "clef_checkpoint":
		root := str(m, "model_local_path")
		if root == "" {
			root = str(m, "model_name")
		}
		dir := join(root, str(m, "model_subfolder"))
		if !filepath.IsAbs(dir) || !nonemptyWeight(join(dir, "joint_head.safetensors")) ||
			configAt(join(dir, "joint_head_config.json")) == nil {
			return errors.New("请选择包含完整 Clef 联合决策头的本机模型")
		}
	default:
		return errors.New("暂不支持该决策头")
	}
	if s.training.device == "cpu" {
		return errors.New("结构化决策训练需要 MLX 或 CUDA，请选择标签分类")
	}
	if m["use_dora"] == true || m["use_loftq"] == true || m["use_pissa"] == true {
		return errors.New("决策模型支持普通 LoRA 和 rsLoRA")
	}
	if m["decision_head_width"] != nil {
		n := num(m, "decision_head_width")
		if n < 64 || n > 4096 || n%64 != 0 || m["decision_head_width"] != float64(n) {
			return errors.New("决策头宽度应为 64 到 4096 之间的 64 的倍数")
		}
	}
	if s.training.device == "mlx" {
		m["optim"] = "adamw_torch"
	}
	return nil
}
