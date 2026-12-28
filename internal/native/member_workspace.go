package native

import (
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
)

func (s *Service) memberPath(p string) bool {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return false
	}
	checked, err := filepath.EvalSymlinks(p)
	if err != nil {
		return false
	}
	base, err := filepath.EvalSymlinks(s.root)
	if err != nil {
		return false
	}
	rel, e := filepath.Rel(base, checked)
	return e == nil && rel != "." && filepath.IsLocal(rel)
}

// Member services never inherit filesystem grants or execute repository
// Python. All compute inputs are bound to the account's own local snapshot.
func (s *Service) memberWeight(id, variant string) (weight, error) {
	if !validRepo(id) && !s.memberPath(id) {
		return weight{}, noAccess
	}
	var match *weight
	for _, v := range s.inventory() {
		if v.partial || v.cache == "" || v.repo == "" || (id != v.repo && id != v.path && id != snapshotRoot(v.path)) ||
			variant != "" && variant != v.q && variant != filepath.Base(v.path) {
			continue
		}
		if v.format == "gguf" && companion(v.path) != "" {
			continue
		}
		if match != nil && match.path != v.path {
			return weight{}, errors.New("请从当前账号的模型库选择一个确定版本")
		}
		match = &v
	}
	if match == nil {
		return weight{}, errors.New("请先将获授权的模型下载到当前账号的模型库")
	}
	return *match, nil
}

func (s *Service) memberComputeModel(id, variant string) (weight, error) {
	v, e := s.memberWeight(id, variant)
	if e != nil {
		return weight{}, e
	}
	if v.format == "gguf" {
		return v, nil
	}
	if v.format == "adapter" {
		return weight{}, noAccess
	}
	// A path in a remote shard index must never select another workspace.
	if err := filepath.WalkDir(v.path, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !s.memberPath(name) {
			return noAccess
		}
		ext := strings.ToLower(filepath.Ext(name))
		if slices.Contains([]string{".py", ".pyc", ".bin", ".pt", ".pth", ".ckpt", ".pkl", ".pickle", ".so", ".dll", ".dylib", ".pyd"}, ext) {
			return errors.New("成员计算仅支持不含外部代码或 Pickle 的 SafeTensors 权重")
		}
		if strings.HasSuffix(d.Name(), ".safetensors.index.json") {
			cfg := configAt(name)
			parts := obj(cfg["weight_map"])
			if len(parts) == 0 {
				return noAccess
			}
			for _, part := range parts {
				key, _ := part.(string)
				if !workspaceBaseName(key) || filepath.Ext(key) != ".safetensors" || !s.memberPath(join(filepath.Dir(name), key)) {
					return noAccess
				}
			}
		}
		if strings.HasSuffix(d.Name(), "config.json") {
			cfg := configAt(name)
			if cfg["auto_map"] != nil || cfg["custom_pipelines"] != nil || cfg["base_model_name_or_path"] != nil || cfg["code_revision"] != nil {
				return noAccess
			}
		}
		return nil
	}); err != nil {
		return weight{}, err
	}
	return v, nil
}

func memberWorkspaceRoute(p, method string) bool {
	if method == "GET" &&
		(p == "hub/proxy/native/api/datasets" || strings.HasPrefix(p, "hub/proxy/native/api/datasets/")) {
		return true
	}
	if memberLibraryRoute(p) || mediaRoute(p) {
		return true
	}
	switch method + " " + p {
	case "GET export/status",
		"GET export/logs",
		"POST export/cancel",
		"POST export/cleanup",
		"POST export/load-checkpoint",
		"POST export/run",
		"POST export/export/base",
		"POST export/export/lora",
		"POST export/export/diffusion-lora",
		"GET models/export-size",
		"GET export/decision-info",
		"GET export/moe-info":
		return true
	case "POST browser/preview",
		"GET browser/preview",
		"GET account/models",
		"POST account/model-plan",
		"POST account/remove-model",
		"GET hub/local",
		"GET hub/cached-gguf",
		"GET hub/cached-models",
		"GET hub/training-models",
		"GET hub/active-downloads",
		"GET hub/download-status",
		"GET hub/download-progress",
		"GET hub/gguf-download-progress",
		"GET hub/transport-status",
		"POST hub/download",
		"POST hub/download/cancel",
		"DELETE hub/download-history",
		"POST inference/engine-route",
		"POST inference/estimate-memory",
		"POST inference/load",
		"POST inference/validate",
		"POST inference/unload",
		"GET inference/load-progress",
		"POST train/source-status",
		"GET train/local-models",
		"POST train/catalog",
		"GET train/hardware",
		"GET train/hardware/visible",
		"GET train/parallel/capabilities",
		"POST train/parallel/plan",
		"GET train/offload",
		"POST train/step-guidance",
		"POST train/config/convert",
		"POST train/runtime",
		"POST train/start",
		"POST train/token-preview",
		"POST train/progress",
		"POST train/stop",
		"POST train/reset",
		"POST train/diffusion/start",
		"POST train/diffusion/progress",
		"POST train/diffusion/stop",
		"POST train/diffusion/reset",
		"GET train/diffusion/info",
		"GET train/diffusion/dataset-examples",
		"POST train/diffusion/dataset",
		"POST train/diffusion/dataset/import-example",
		"GET models/checkpoints",
		"GET resources",
		"POST resources/plan",
		"GET settings/embedding-model",
		"GET hub/datasets/local",
		"POST hub/datasets/upload",
		"DELETE hub/datasets/local/upload",
		"GET hub/datasets/cached",
		"POST hub/datasets/local-options",
		"POST hub/datasets/hub-options",
		"POST hub/datasets/check-format",
		"GET hub/datasets/active-downloads",
		"POST hub/datasets/download",
		"GET hub/datasets/download-progress",
		"GET hub/datasets/download-status",
		"GET hub/datasets/transport-status",
		"POST hub/datasets/download/cancel",
		"DELETE hub/datasets/download-history":
		return true
	}
	return (method == "GET" && (strings.HasPrefix(p, "models/config/") || strings.HasPrefix(p, "train/start-requests/"))) ||
		strings.HasPrefix(p, "train/diffusion/dataset/") ||
		strings.HasPrefix(p, "settings/generation-presets/training")
}

func memberFiles(files []file) []file {
	out := make([]file, 0, len(files))
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f.Name)) {
		case ".gguf",
			".safetensors",
			".json",
			".txt",
			".jinja",
			".model",
			".tiktoken",
			".vocab",
			".spm",
			".bpe",
			".merges":
			if safeFile(f.Name) {
				out = append(out, f)
			}
		}
	}
	return out
}

func (s *Service) accountModels(r *http.Request, p string, m M) (any, error) {
	if s.member == nil {
		return nil, noAccess
	}
	g, e := s.member.grant()
	if e != nil {
		return nil, e
	}
	switch p {
	case "account/models":
		items := []M{}
		for _, v := range s.inventory() {
			if v.cache == "" || !validRepo(v.repo) || v.format == "gguf" && companion(v.path) != "" {
				continue
			}
			row := v.row(s.cache())
			row["name"] = filepath.Base(v.path)
			s.mu.Lock()
			for _, srv := range s.models {
				if !srv.stopping && srv.file == v.path && g.allowsModel(srv.publicID(), srv.repo) {
					row["loaded"] = true
					row["api_id"] = srv.publicID()
				}
			}
			s.mu.Unlock()
			items = append(items, row)
		}
		return M{"items": items, "rules": g.member}, nil
	case "account/remove-model":
		v, e := s.memberWeight(str(m, "path"), "")
		if e != nil {
			return nil, e
		}
		if filepath.Dir(v.cache) != s.cache() || !s.memberPath(v.cache) || str(m, "confirm") != v.repo {
			return nil, noAccess
		}
		return s.manageFiles("hub/delete-cached", "DELETE", M{"repo_id": v.repo, "cache_path": v.cache})
	case "account/model-plan":
		repo := str(m, "repo_id")
		o, e := s.modelOrigin(r, repo, "huggingface")
		if e != nil {
			return nil, e
		}
		x, e := o.manifest(r.Context())
		if e != nil {
			return nil, e
		}
		if !revision.MatchString(x.SHA) {
			return nil, errors.New("无法固定仓库版本")
		}
		variants := []M{}
		for q, files := range x.plans() {
			variants = append(variants, M{"id": q, "size": planSize(files)})
		}
		slices.SortFunc(variants, func(a, b M) int { return strings.Compare(str(a, "id"), str(b, "id")) })
		files := memberFiles(snapshotFiles(x))
		if slices.ContainsFunc(files, func(f file) bool { return strings.HasSuffix(f.Name, ".safetensors") }) {
			variants = append(variants, M{"id": "", "size": planSize(files)})
		}
		if len(variants) == 0 {
			return nil, errors.New("仓库中没有可用的 GGUF 或 SafeTensors 模型")
		}
		return M{"variants": variants, "repo_id": repo, "revision": x.SHA}, nil
	}
	return nil, pass
}

func (s *Service) memberTraining(m M, media bool) error {
	if m["trust_remote_code"] == true || m["enable_wandb"] == true || m["enable_tensorboard"] == true || len(obj(m["s3_config"])) > 0 || str(m, "tensorboard_dir") != "" ||
		m["is_dataset_image"] == true || m["is_dataset_audio"] == true || m["is_decision"] == true ||
		str(m, "model_subfolder") != "" ||
		obj(m["drafter"])["enabled"] == true ||
		obj(m["grpo"])["use_vllm"] == true ||
		str(m, "cond_cache_dir") != "" {
		return errors.New("成员训练仅可使用已下载的本机权重和独立工作区数据，不能执行自定义代码、外部日志或访问服务器文件")
	}
	for k := range m {
		if strings.HasPrefix(k, "_") {
			delete(m, k)
		}
	}
	for _, key := range []string{"release_models", "wandb_token", "hf_token", "approved_remote_code_fingerprint", "tensorboard_dir"} {
		delete(m, key)
	}
	if p := str(m, "resume_from_checkpoint"); p != "" && !s.memberPath(p) {
		return noAccess
	}
	if p := str(m, "dataset_local_path"); p != "" && !s.memberPath(p) {
		return noAccess
	}
	if media {
		id := str(m, "base_model")
		v, e := s.memberComputeModel(id, "")
		if e != nil {
			return e
		}
		if v.format != "diffusers" {
			return errors.New("请选择账号模型库中的完整 Diffusers 目录")
		}
		m["base_model"] = v.path
		path := str(m, "data_dir")
		if filepath.IsAbs(path) {
			if !s.memberPath(path) || filepath.Dir(path) != join(s.root, workspaceDir, "assets", "datasets", "diffusion") {
				return noAccess
			}
			m["data_dir"] = filepath.Base(path)
		}
		if !workspaceBaseName(str(m, "data_dir")) || strings.HasPrefix(str(m, "data_dir"), ".") {
			return noAccess
		}
		return nil
	}
	id := str(m, "model_local_path")
	if id == "" {
		id = str(m, "model_name")
	}
	v, e := s.memberComputeModel(id, str(m, "gguf_variant"))
	if e != nil {
		return e
	}
	if v.format == "diffusers" {
		return errors.New("请在生成模型页面训练扩散模型")
	}
	m["model_name"], m["model_local_path"] = v.repo, v.path
	if repo := str(m, "hf_dataset"); repo != "" && str(m, "dataset_local_path") == "" {
		return errors.New("请先下载数据集并选择账号内的缓存版本")
	}
	return nil
}

// Apply these checks after JSON decoding so callers cannot override the
// resolved model or add extra CLI flags by sending another request body.
func (s *Service) memberInput(r *http.Request, p string, m M) error {
	if mediaRoute(p) {
		return s.memberMedia(r, p, m)
	}
	switch p {
	case "hub/download":
		if str(m, "download_dir") != "" || str(m, "update_cache_path") != "" || m["files"] != nil ||
			m["scope_id"] != nil ||
			!revision.MatchString(str(m, "revision")) {
			return noAccess
		}
	case "inference/estimate-memory", "inference/validate", "inference/engine-route", "inference/load":
		v, e := s.memberComputeModel(str(m, "model_path"), str(m, "gguf_variant"))
		if e != nil {
			return e
		}
		if !slices.Contains([]string{"", "auto", "llama.cpp", "mlx-lm", "transformers"}, str(m, "engine")) ||
			v.format == "diffusers" {
			return noAccess
		}
		for k := range m {
			if !slices.Contains(
				[]string{
					"engine",
					"load_request_id",
					"max_seq_length",
					"gguf_variant",
					"n_gpu_layers",
					"parallel_slots",
					"cache_type_kv",
					"flash_attention",
					"cpu_threads",
					"disable_vision",
					"mlx_kv_bits",
				},
				k,
			) {
				delete(m, k)
			}
		}
		m["model_path"], m["task_local_only"], m["disable_vision"], m["require_idle"] = v.path, true, true, true
		if str(m, "engine") == "" || str(m, "engine") == "auto" {
			switch {
			case v.format == "gguf":
				m["engine"] = "llama.cpp"
			case s.training.device == "mlx":
				m["engine"] = "mlx-lm"
			default:
				m["engine"] = "transformers"
			}
		}
	case "train/start", "train/diffusion/start", "train/token-preview":
		return s.memberTraining(m, p == "train/diffusion/start")
	case "train/parallel/plan", "resources/plan":
		for _, k := range []string{"model_name", "model_local_path", "base_model"} {
			if path := str(m, k); path != "" && !validRepo(path) && !s.memberPath(path) {
				return noAccess
			}
		}
	case "export/load-checkpoint":
		return s.memberArtifact(str(m, "checkpoint_path"))
	case "models/export-size", "export/decision-info", "export/moe-info":
		path := r.URL.Query().Get("model")
		if path == "" {
			path = r.URL.Query().Get("checkpoint_path")
		}
		return s.memberArtifact(path)
	case "models/checkpoints":
		if r.URL.Query().Get("outputs_dir") != "" {
			return noAccess
		}
	default:
		if strings.HasPrefix(p, "models/config/") {
			id := strings.TrimPrefix(p, "models/config/")
			if name := r.URL.Query().Get("local_path"); name != "" {
				id = name
			}
			if _, e := s.memberWeight(id, ""); e != nil {
				return e
			}
		}
	}
	return nil
}

func (s *Service) memberArtifact(path string) error {
	if !s.memberPath(path) {
		return noAccess
	}
	dir := path
	if filepath.Base(path) == "pytorch_lora_weights.safetensors" ||
		strings.HasPrefix(filepath.Base(path), "checkpoint-") {
		dir = filepath.Dir(path)
	}
	if filepath.Dir(dir) != s.workspaceLocation("fineTunes") {
		v, e := s.memberComputeModel(path, "")
		if e != nil || v.path != path {
			return noAccess
		}
		return nil
	}
	id := string(smallFile(join(dir, trainingMarker)))
	if !jobKey.MatchString(id) {
		return noAccess
	}
	row, e := one(s.db, "SELECT record AS run_json, config AS config_json FROM bq_train_runs WHERE id=?", id)
	if e != nil || !ownsTrainingOutput(obj(row["run"])) || str(obj(row["run"]), "output_dir") != dir {
		return noAccess
	}
	opts := obj(row["config"])
	model := str(opts, "model_local_path")
	if model == "" {
		model = str(opts, "base_model")
	}
	_, e = s.memberComputeModel(model, str(opts, "gguf_variant"))
	return e
}

func memberLibraryRoute(p string) bool {
	switch p {
	case "library",
		"library/items",
		"library/favorites",
		"library/uploads",
		"library/folders",
		"library/items/stream",
		"library/items/thumbnail",
		"library/items/download",
		"library/items/opened",
		"library/items/delete",
		"library/items/stream-url",
		"library/items/project":
		return true
	}
	return strings.HasPrefix(p, "library/folders/") || strings.HasPrefix(p, "library/uploads/")
}

func (s *Service) memberMedia(r *http.Request, p string, m M) error {
	if r.Method != "POST" {
		return nil
	}
	if p == "inference/audio/stt/load" || p == "inference/audio/stt/validate" {
		engine := str(m, "engine")
		if engine == "" {
			engine = "gguf"
		}
		repo, _, e := speechFiles(str(m, "model"), engine, str(m, "gguf_variant"))
		g, err := s.member.grant()
		if err != nil || e != nil || !g.allowsModel("", repo) {
			return noAccess
		}
		return nil
	}
	if !strings.HasPrefix(p, "inference/images/") && !strings.HasPrefix(p, "inference/video/") {
		return nil
	}
	if strings.HasSuffix(p, "/load") || strings.HasSuffix(p, "/download-plan") {
		id := str(m, "model_path")
		for _, key := range []string{"clip_l_file", "vae_file", "text_encoder_file", "gguf_filename"} {
			file := str(m, key)
			if file != "" && (!safeFile(file) || filepath.IsAbs(file)) {
				return noAccess
			}
		}
		if m["trust_remote_code"] == true {
			return noAccess
		}
		if filepath.IsAbs(id) {
			if _, e := s.memberComputeModel(id, ""); e != nil {
				return e
			}
		} else if validRepo(id) {
			g, e := s.member.grant()
			if e != nil || !g.allowsModel("", id) {
				return noAccess
			}
			if s.usePipeline(m) {
				v, e := s.memberComputeModel(id, "")
				if e != nil || v.format != "diffusers" {
					return errors.New("请先在账号模型库下载该 Diffusers 管线")
				}
			}
		} else {
			return noAccess
		}
	}
	for _, raw := range list(m["loras"]) {
		path := str(obj(raw), "id")
		if s.memberArtifact(path) != nil {
			return noAccess
		}
	}
	if c := obj(m["controlnet"]); len(c) > 0 {
		if _, e := s.memberWeight(str(c, "id"), ""); e != nil {
			return noAccess
		}
	}
	return nil
}
