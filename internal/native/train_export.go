package native

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"bqtrain/internal/hostenv"
)

type exportJob struct {
	id     string
	active bool
	pid    int
	cancel context.CancelFunc
	run    M
	logs   []M
}

func (j *exportJob) log(line string) {
	j.logs = append(j.logs, M{"seq": len(j.logs) + 1, "stream": "stdout", "line": line})
}
func (s *Service) exportHTTP(r *http.Request, p string, m M) (any, error) {
	q := r.URL.Query()
	t := &s.training
	switch r.Method + " " + p {
	case "GET models/checkpoints":
		return s.trainingCheckpoints(q.Get("outputs_dir"))
	case "GET export/decision-info", "GET export/moe-info", "GET models/export-size":
		path := q.Get("model")
		if path == "" {
			path = q.Get("checkpoint_path")
		}
		return s.inspectExport(r, path)
	case "POST export/run",
		"POST export/export/base",
		"POST export/export/lora",
		"POST export/export/diffusion-lora",
		"POST export/convert/q4nx":
		return s.runExport(p, m)
	case "POST export/llm-compressor-probe", "GET export/llm-compressor-probe":
		return s.probeCompression(r.Context())
	}
	t.Lock()
	defer t.Unlock()
	j := t.export
	switch r.Method + " " + p {
	case "GET export/status":
		status := M{
			"current_checkpoint": t.checkpoint,
			"last_op_id":         t.loadID,
			"is_export_active":   false,
			"last_op_seq":        0,
		}
		if j != nil {
			status["run"] = maps.Clone(j.run)
			status["last_op_id"] = j.id
			status["last_op_status"] = j.run["phase"]
			status["is_export_active"] = j.active
			status["last_op_seq"] = len(j.logs)
		}
		return status, nil
	case "GET export/logs":
		since, _ := strconv.Atoi(q.Get("since"))
		logs := []M{}
		if j != nil {
			logs = j.logs
		}
		return M{"cursor": len(logs), "entries": slices.Clone(logs[min(len(logs), max(0, since)):])}, nil
	case "POST export/cancel":
		if j == nil || !j.active || str(m, "expected_op_id") != j.id {
			return nil, errors.New("导出任务已变更")
		}
		j.cancel()
		return M{"success": true}, nil
	case "POST export/cleanup":
		if t.busy() {
			return nil, errors.New("请等待任务完成")
		}
		t.checkpoint = ""
		t.loadID = ""
		t.loadOptions = nil
		return M{"success": true}, nil
	case "POST export/load-checkpoint":
		if t.busy() {
			return nil, errors.New("请等待当前任务完成")
		}
		path := str(m, "checkpoint_path")
		if path == "" {
			return nil, errors.New("请选择可安全加载的模型")
		}
		if !validRepo(path) {
			if st, e := os.Stat(path); e != nil || !st.IsDir() || !filepath.IsAbs(path) {
				return nil, errors.New("模型目录不存在")
			}
		}
		if e := s.checkCode(m, path); e != nil {
			return nil, e
		}
		opts, err := exportLoadOptions(m)
		if err != nil {
			return nil, err
		}
		t.checkpoint = path
		t.loadID = str(m, "op_id")
		t.loadOptions = opts
		return M{"success": true}, nil
	}
	return nil, pass
}

// Keep only numeric model loading options between the preflight and the
// matching export. In particular, never retain an access token in this slot.
func exportLoadOptions(load M) (M, error) {
	if e := validateRange(load, "max_seq_length", 128, 32768, true); e != nil {
		return nil, e
	}
	if load["offload_layers"] != "auto" {
		if e := validateRange(load, "offload_layers", 0, 1024, true); e != nil {
			return nil, e
		}
	}
	if v := load["load_in_4bit"]; v != nil && v != true && v != false {
		return nil, errors.New("加载精度无效")
	}
	opts := M{}
	if c, ok := load["_code_review"].(*codeReview); ok {
		opts["_code_review"] = c
	}
	for _, k := range []string{"load_in_4bit", "offload_layers", "max_seq_length"} {
		if load[k] != nil {
			opts[k] = load[k]
		}
	}
	return opts, nil
}

func (s *Service) runExport(route string, m M) (any, error) {
	t := &s.training
	id := str(m, "op_id")
	if id == "" {
		id = randomID()
	}
	if !jobKey.MatchString(id) {
		return nil, errors.New("无效的操作标识")
	}
	load := obj(m["load"])
	if e := s.checkCode(load, str(load, "checkpoint_path")); e != nil {
		return nil, e
	}
	loadOpts, err := exportLoadOptions(load)
	if err != nil {
		return nil, err
	}
	source := str(load, "checkpoint_path")
	items := []M{}
	add := func(kind string, item M) {
		if len(item) == 0 {
			return
		}
		item = maps.Clone(item)
		item["kind"] = kind
		if str(item, "hf_token") == "" {
			item["hf_token"] = load["hf_token"]
		}
		items = append(items, item)
	}
	switch route {
	case "export/run":
		for _, v := range list(m["merged"]) {
			add("merged", obj(v))
		}
		for _, k := range []string{"gguf", "lora"} {
			add(k, obj(m[k]))
		}
	case "export/export/diffusion-lora":
		source = str(m, "lora_id")
		add("diffusion", m)
	case "export/convert/q4nx":
		source = str(m, "gguf_path")
		if source == "" {
			source = str(m, "repo_id")
		}
		add("q4nx", m)
	default:
		source = str(m, "expected_checkpoint")
		add(filepath.Base(route), m)
	}
	if len(items) == 0 || len(items) > 32 || source == "" ||
		m["trust_remote_code"] == true {
		return nil, errors.New("请检查导出来源和格式")
	}
	if !filepath.IsAbs(source) && !validRepo(source) {
		return nil, errors.New("请指定本机模型的绝对路径或 Hub 标识")
	}
	if s.member != nil {
		if e := s.memberArtifact(source); e != nil {
			return nil, e
		}
		if len(list(m["release_models"])) > 0 {
			return nil, noAccess
		}
		delete(m, "release_models")
		for _, item := range items {
			if !filepath.IsLocal(str(item, "save_directory")) || item["push_to_hub"] == true ||
				item["npu_q4nx"] == true ||
				item["reap"] != nil ||
				str(item, "compressed_method") != "" {
				return nil, noAccess
			}
		}
	}
	for _, item := range items {
		if e := s.validateExport(item); e != nil {
			return nil, e
		}
	}
	t.Lock()
	if t.busy() || s.ctx.Err() != nil {
		t.Unlock()
		return nil, errors.New("已有训练或导出任务正在执行")
	}
	if route == "export/export/base" || route == "export/export/lora" {
		if source != t.checkpoint || t.loadID != "" && id != t.loadID {
			t.Unlock()
			return nil, errors.New("检查点或操作标识已变更")
		}
		loadOpts = t.loadOptions
	}
	for _, item := range items {
		item["_load"] = loadOpts
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	j := &exportJob{
		id:     id,
		cancel: cancel,
		active: true,
		logs:   []M{},
		run: M{
			"id":          id,
			"phase":       "exporting",
			"steps_total": len(items),
			"steps_done":  0,
			"outputs":     []any{},
			"summary":     safeTrainingConfig(obj(m["summary"])),
		},
	}
	t.export = j
	j.run["phase"] = "queued"
	t.Unlock()
	release, err := s.compute.reserve(ctx, "export", true, true, cancel)
	if err == nil {
		defer release()
		err = s.retireIdle(ctx, m["release_models"])
	}
	t.Lock()
	if err == nil {
		j.run["phase"] = "exporting"
	}
	t.Unlock()
	var result M
	var staged string
	started := func(pid int) { t.Lock(); j.pid = pid; t.Unlock() }
	for _, item := range items {
		if err != nil {
			break
		}
		t.Lock()
		method := str(item, "compressed_method")
		if method != "" {
			j.log("准备压缩模型 · " + method)
		} else {
			j.log("准备导出 " + str(item, "kind"))
		}
		t.Unlock()
		if method != "" {
			if staged == "" {
				staged, err = s.stageCompression(ctx, source, item, started)
				if err != nil {
					break
				}
				defer os.RemoveAll(staged)
			}
			item["_staged"] = staged
		}
		result, err = s.exportItem(ctx, source, item, started)
		if err != nil {
			break
		}
		t.Lock()
		j.pid = 0
		j.run["steps_done"] = num(j.run, "steps_done") + 1
		j.run["outputs"] = append(list(j.run["outputs"]), result)
		j.log("已保存 " + str(result, "output_path"))
		t.Unlock()
	}
	s.invalidate()
	t.Lock()
	defer t.Unlock()
	j.active = false
	j.pid = 0
	if err != nil {
		j.run["phase"] = "error"
		if ctx.Err() != nil {
			j.run["phase"] = "cancelled"
		}
		j.run["error"] = err.Error()
		j.log(err.Error())
		return nil, err
	}
	j.run["phase"] = "success"
	if route == "export/run" {
		return j.run, nil
	}
	return M{"success": true, "details": result}, nil
}
func (s *Service) exportItem(ctx context.Context, source string, item M, started func(int)) (M, error) {
	dest := str(item, "save_directory")
	if dest == "" || filepath.Clean(dest) == "." {
		return nil, errors.New("请填写新导出目录")
	}
	if !filepath.IsAbs(dest) {
		if !filepath.IsLocal(dest) {
			return nil, errors.New("导出路径不能离开工作区")
		}
		root, e := s.libraryDefaultDir("exports", true)
		if e != nil {
			return nil, e
		}
		defer root.Close()
		if parent := filepath.Dir(dest); parent != "." {
			if e = cacheDir(root, parent); e != nil {
				return nil, e
			}
		}
		dest = join(root.Name(), dest)
	}
	if _, e := os.Lstat(dest); !os.IsNotExist(e) {
		return nil, errors.New("目标已存在或不可访问，请更换导出目录")
	}
	if e := os.MkdirAll(filepath.Dir(dest), 0700); e != nil {
		return nil, e
	}
	tmp, e := os.MkdirTemp(filepath.Dir(dest), ".bq-export-")
	if e != nil {
		return nil, e
	}
	defer os.RemoveAll(tmp)
	kind := str(item, "kind")
	cfg := M{"kind": kind, "source": source, "output": tmp, "options": item, "hf_token": item["hf_token"]}
	switch {
	case layaCheckpoint(source):
		if kind != "merged" && kind != "base" || item["reap"] != nil || str(item, "compressed_method") != "" ||
			str(item, "format_type") == "4-bit (FP4)" {
			return nil, errors.New("Laya 使用合并权重导出")
		}
		e = copyExportFile(ctx, join(source, "model.safetensors"), tmp)
	case str(item, "compressed_method") != "":
		e = s.compressModel(ctx, item, tmp, started)
	case kind == "q4nx":
		e = s.convertQ4NX(ctx, item, tmp, started)
	case kind == "diffusion":
		if !filepath.IsAbs(source) || filepath.Ext(source) != ".safetensors" {
			return nil, errors.New("找不到此媒体适配器")
		}
		e = copyExportFile(ctx, source, tmp)
	case kind == "lora" && item["gguf"] != true && filepath.IsAbs(source) && nativeAdapterFormat(source, str(item, "adapter_format")):
		e = copyAdapter(ctx, source, tmp)
	default:
		cfg["llama_dir"], _ = s.engineDir()
		if dir := os.Getenv("BQTRAIN_LLAMA_CONVERTER_DIR"); filepath.IsAbs(dir) {
			cfg["converter_dir"] = dir
		}
		_, e = s.runWorker(ctx, "export", cfg, started, nil)
	}
	if e != nil {
		return nil, e
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	files, e := exportFiles(tmp, kind, item["gguf"] == true)
	if e != nil {
		return nil, e
	}
	// The same allow-list governs local installation and publication. A
	// third-party saver may leave a log, helper script or training state.
	created, e := os.ReadDir(tmp)
	if e != nil {
		return nil, e
	}
	for _, entry := range created {
		if !slices.Contains(files, entry.Name()) {
			if e = os.Remove(join(tmp, entry.Name())); e != nil {
				return nil, e
			}
		}
	}
	if (kind == "lora" || kind == "merged" || kind == "base") && filepath.IsAbs(source) {
		if layaCheckpoint(source) {
			added, err := copyLayaConfig(ctx, source, tmp)
			if err != nil {
				return nil, err
			}
			files = append(files, added...)
		}
		extra, err := copyEncoderModules(ctx, source, tmp)
		if err != nil {
			return nil, err
		}
		files = append(files, extra...)
	}
	result := M{"output_path": dest, "quantizations": item["quantization_method"]}
	if kind == "gguf" && item["npu_q4nx"] == true {
		const sub = "npu-q4nx"
		base := source
		if filepath.IsAbs(source) {
			if ac := configAt(join(source, "adapter_config.json")); ac != nil {
				base = str(ac, "base_model_name_or_path")
			}
		}
		input := ""
		for _, name := range files {
			if !gguf(name) {
				continue
			}
			header, err := readBaseGGUF(join(tmp, name))
			if err == nil && q4nxType(header) {
				input = join(tmp, name)
				break
			}
		}
		if input == "" {
			return nil, errors.New("未生成适用于 Q4NX 的 GGUF 文件")
		}
		if e = os.Mkdir(join(tmp, sub), 0700); e != nil {
			return nil, e
		}
		request := M{"gguf_path": input, "base_model": base, "hf_token": item["hf_token"]}
		if e = s.convertQ4NX(ctx, request, join(tmp, sub), started); e != nil {
			return nil, e
		}
		result["npu_q4nx"] = join(dest, sub)
	}
	if item["push_to_hub"] == true {
		if info := configAt(join(tmp, "unsloth_decision_config.json")); info != nil {
			base := str(item, "base_model_id")
			if base == "" {
				base = str(info, "base_model")
			}
			if !validRepo(base) {
				return nil, errors.New("发布决策模型需要指定基础模型仓库 ID")
			}
			info["base_model"] = base
			if e := hostenv.WritePrivate(join(tmp, "unsloth_decision_config.json"), []byte(encode(info))); e != nil {
				return nil, e
			}
		}
		if kind == "lora" {
			// The local base path is not meaningful in a published adapter.
			ac := configAt(join(tmp, "adapter_config.json"))
			base := str(item, "base_model_id")
			if base == "" {
				base = str(ac, "base_model_name_or_path")
			}
			if !validRepo(base) {
				return nil, errors.New("发布适配器时请填写有效的基础模型仓库 ID，避免公开本机路径")
			}
			ac["base_model_name_or_path"] = base
			if ac["model"] != nil {
				ac["model"] = base
			}
			if e := hostenv.WritePrivate(join(tmp, "adapter_config.json"), []byte(encode(ac))); e != nil {
				return nil, e
			}
		}
		_, e = s.runWorker(
			ctx,
			"publish",
			M{
				"files":     files,
				"directory": tmp,
				"repo":      item["repo_id"],
				"private":   item["private"] != false,
				"hf_token":  item["hf_token"],
			},
			started,
			nil,
		)
		if e != nil {
			return nil, e
		}
	}
	if _, e = os.Lstat(dest); !os.IsNotExist(e) {
		return nil, errors.New("导出目录已被占用")
	}
	if e = os.Rename(tmp, dest); e != nil {
		return nil, e
	}
	return result, nil
}

var ggufQuantization = regexp.MustCompile("^(?:BF16|F(?:16|32)|Q[2-8]_(?:[01]|K(?:_[SML])?)|IQ[1-4]_(?:XXS|XS|S|M|NL))$")

func (s *Service) validateExport(item M) error {
	kind := str(item, "kind")
	if kind == "q4nx" {
		return s.validateQ4NX(item)
	}
	if item["push_to_hub"] == true &&
		(!validRepo(str(item, "repo_id")) || !strings.Contains(str(item, "repo_id"), "/") || s.endpoint() != recipeHub || kind == "diffusion") {
		return errors.New("发布需要有效的仓库 ID 和官方 Hub 地址")
	}
	if str(item, "compressed_method") != "" {
		if err := s.validateCompression(item); err != nil {
			return err
		}
	}
	if item["npu_q4nx"] == true {
		if kind != "gguf" || q4nxConverter() == "" || s.q4nxPython() == "" || item["push_to_hub"] == true {
			return errors.New("Q4NX 需要本机转换器，且仅支持保存到本机")
		}
		if !slices.ContainsFunc(list(item["quantization_method"]), func(q any) bool {
			name, _ := q.(string)
			return slices.Contains([]string{"Q4_0", "Q4_1", "Q4_K_M"}, strings.ToUpper(name))
		}) {
			return errors.New("Q4NX 需同时导出 Q4_0、Q4_1 或 Q4_K_M")
		}
	}
	if item["reap"] != nil {
		plan := obj(item["reap"])
		if (kind != "merged" && kind != "gguf" && kind != "base") || str(item, "format_type") == "4-bit (FP4)" {
			return errors.New("REAP 适用于完整模型、16 位合并与 GGUF 转换")
		}
		sparsity, ok := plan["sparsity"].(float64)
		if !ok || !(sparsity > 0 && sparsity < 1) || plan["num_calibration_samples"] == nil ||
			validateRange(plan, "num_calibration_samples", 8, 4096, true) != nil {
			return errors.New("请检查专家裁剪比例和校准样本数")
		}
		data := str(plan, "dataset")
		if filepath.IsAbs(data) {
			if err := s.localDataset(s.ctx, newDatasetRows(1, false), data); err != nil {
				return errors.New("请重新选择本地校准数据文件")
			}
		} else if !validRepo(data) || !strings.Contains(data, "/") {
			return errors.New("请指定 REAP 校准文件或 Hub 数据集 ID")
		}
	}
	if kind == "gguf" {
		qs := list(item["quantization_method"])
		if len(qs) == 0 || len(qs) > 32 {
			return errors.New("请选择 GGUF 量化方法")
		}
		for _, q := range qs {
			name, _ := q.(string)
			if !ggufQuantization.MatchString(strings.ToUpper(name)) {
				return errors.New("无效的 GGUF 量化方法")
			}
		}
		if item["imatrix"] == true || str(item, "imatrix_path") != "" {
			name := str(item, "imatrix_path")
			if st, e := os.Stat(name); !filepath.IsAbs(name) || e != nil || !st.Mode().IsRegular() {
				return errors.New("请选择已有的重要性矩阵文件")
			}
			if s.training.device == "cuda" {
				return errors.New("当前 CUDA 导出路径不支持自定义重要性矩阵")
			}
		}
	}
	if kind == "lora" {
		switch str(item, "adapter_format") {
		case "", "mlx", "peft":
		default:
			return errors.New("未知适配器格式")
		}
	}
	if kind == "merged" {
		switch str(item, "format_type") {
		case "", "16-bit (FP16)":
		case "4-bit (FP4)":
			if s.training.device != "cuda" {
				return errors.New("4 位合并需要 CUDA 和 Unsloth")
			}
		default:
			return errors.New("不支持的合并精度")
		}
	}
	return nil
}
