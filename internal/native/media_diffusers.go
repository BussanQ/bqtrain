package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func diffusionIndex(root string) string {
	if !filepath.IsAbs(root) {
		return ""
	}
	for _, name := range []string{"model_index.json", "modular_model_index.json"} {
		path := join(root, name)
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && st.Size() > 2 {
			return path
		}
	}
	return ""
}

func (s *Service) cachedPipeline(repo string) string {
	for _, name := range []string{"model_index.json", "modular_model_index.json"} {
		if p := s.cachedMedia(repo, name); p != "" {
			return filepath.Dir(p)
		}
	}
	return ""
}

func (s *Service) checkVideoDevice() error {
	device := s.computeHost().training.device
	if !isAccelerator(device) && device != "mlx" {
		return errors.New("本机 Diffusers 视频生成需要硬件加速，无法使用 CPU")
	}
	return nil
}

func pipelineKind(f mediaFamily) string {
	if f.video() {
		return "video"
	}
	return "image"
}

func (s *Service) pipelineCatalog() []M {
	var out []M
	seen := map[string]bool{}
	for _, v := range mediaPresets {
		seen[v.id] = true
	}
	for _, f := range slices.Concat(mediaFamilies, inferenceFamilies) {
		for _, base := range slices.Concat([]string{f.repo}, additionalBases[f.name], generationBases[f.name]) {
			for _, id := range []string{base, deploymentBases[base]} {
				if id == "" || seen[id] {
					continue
				}
				seen[id] = true
				out = append(
					out,
					M{
						"id":           id,
						"display_name": filepath.Base(id),
						"kind":         pipelineKind(f),
						"family":       f.name,
						"engine":       "diffusers",
						"downloaded":   s.cachedPipeline(id) != "",
					},
				)
			}
		}
	}
	return out
}

func (s *Service) usePipeline(m M) bool {
	switch str(m, "engine") {
	case "diffusers":
		return true
	case "", "auto":
	default:
		return false
	}
	base := strings.TrimSpace(str(m, "model_path"))
	if str(m, "gguf_filename") != "" || isMediaWeight(base) {
		return false
	}
	if filepath.IsAbs(base) {
		return diffusionIndex(base) != ""
	}
	if !validRepo(base) {
		return false
	}
	for _, p := range mediaPresets {
		if p.id == base {
			return s.cachedPipeline(base) != "" && s.cachedMedia(base, p.file) == ""
		}
	}
	return detectRenderFamily(base).name != "" || s.cachedPipeline(base) != ""
}

// Keep only full Diffusers components and tokenizer assets. Root single-file
// checkpoints, alternate formats, and executable custom code are separate.
func pipelineFiles(x manifest, family, h3 string) ([]file, error) {
	var files []file
	index, weights := false, false
	for _, f := range x.Siblings {
		n := f.Name
		if n == "model_index.json" || n == "modular_model_index.json" {
			index = true
		} else if family == "moss-image" && n == "pipeline_moss_image.py" {
			// The grant and a second hash check are mandatory at launch.
		} else {
			dir, _, ok := strings.Cut(n, "/")
			if !ok || !slices.Contains([]string{"vae", "vae_encoder", "vae_decoder", "transformer", "scheduler", "audio_scheduler", "connectors", "audio_vae", "vocoder", "unet", "feature_extractor", "safety_checker", "image_encoder", "tokenizer", "tokenizer_2", "tokenizer_3", "processor", "text_encoder", "text_encoder_2", "text_encoder_3", "image_processor", "video_processor", "guider", "prompt_upsampler", "transformer_2", "transformer_ref", "unconditional_transformer", "transformer_diffusers", "vae_diffusers", "text_tokenizer", "sound_tokenizer", "ocr_guider", "tokenizer_4", "text_encoder_4", "duration_head", "diffusion_decoder", "prompt_enhancer"}, dir) {
				continue
			}
			if family == "minimax-h3" && (dir == "transformer_ref" && h3 != "ref2va" || dir == "transformer" && h3 == "ref2va") {
				continue
			}
			if family == "minimax-h3-image" && (dir == "vae" || dir == "transformer") {
				continue
			}
			switch strings.ToLower(filepath.Ext(n)) {
			case ".safetensors":
				if strings.Contains(n, ".fp16.") || strings.Contains(n, ".bf16.") || strings.Contains(n, ".non_ema.") {
					continue
				}
				weights = true
			case ".json", ".txt", ".model", ".jinja", ".tiktoken", ".vocab", ".spm":
			default:
				continue
			}
		}
		files = append(files, f)
	}
	if !index || !weights {
		return nil, errors.New("该仓库没有完整的 Diffusers 管线和 SafeTensors 组件")
	}
	return verifyManifestFiles(files, false)
}

func localPipelineSize(base string) (int64, error) {
	var n int64
	weights := false
	if diffusionIndex(base) == "" {
		return 0, errors.New("请选择含 model_index.json 或 modular_model_index.json 的 Diffusers 目录")
	}
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.IsDir() {
			if p != base && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(p, ".safetensors") {
			if e = checkMediaWeight(p, false); e != nil {
				return e
			}
			weights = true
		}
		if st, e := os.Stat(p); e == nil && st.Mode().IsRegular() {
			n += st.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if !weights {
		return 0, errors.New("Diffusers 目录缺少 SafeTensors 权重，请完成模型下载")
	}
	return n, nil
}

func (s *Service) pipelinePlan(r *http.Request, kind string, m M, load *mediaLoad, model *mediaModel) (M, error) {
	id := strings.TrimSpace(str(m, "model_path"))
	if !filepath.IsAbs(id) && !validRepo(id) {
		return nil, errors.New("请选择本机管线目录或模型仓库")
	}
	if str(m, "gguf_filename") != "" || isMediaWeight(id) {
		return nil, errors.New("请清除单文件选择，使用完整的 Diffusers 模型目录")
	}
	out := M{"engine": "diffusers", "total_bytes": 0, "entries": []M{}}
	base := id
	if !filepath.IsAbs(base) {
		base = s.cachedPipeline(id)
	}
	f := detectRenderFamily(id)
	if base != "" {
		if actual := detectRenderFamily(base); actual.name != "" && (f.name == "" || f.pipeline != actual.pipeline) {
			f = actual
		}
	}
	if f.name == "" || kind != pipelineKind(f) {
		return nil, errors.New("无法识别此类扩散管线，请检查模型系列与图像或视频类型")
	}
	opts, e := s.visualOptions(f, m)
	if e != nil {
		return nil, e
	}
	h3 := str(m, "h3_task")
	if h3 != "" && (f.name != "minimax-h3" || !slices.Contains([]string{"ref2va", "fl2va"}, h3)) {
		return nil, errors.New("请选择有效的 MiniMax H3 任务")
	}
	if f.name == "minimax-h3" {
		if h3 == "" {
			h3 = "fl2va"
		}
		if base != "" {
			partition := "transformer"
			if h3 == "ref2va" {
				partition = "transformer_ref"
			}
			if !nonemptyWeight(join(base, partition, "config.json")) {
				if filepath.IsAbs(id) {
					return nil, fmt.Errorf("此目录缺少 %s，请选择对应的 H3 分区", partition)
				}
				base = ""
			}
		}
	}
	out["family"] = f.name
	if f.video() {
		if err := s.checkVideoDevice(); err != nil {
			return nil, err
		}
	}
	if s.TrainingPython() == "" {
		return nil, errors.New("请先配置含 Diffusers 的独立计算环境")
	}
	if e := s.checkCode(m, id); e != nil {
		return nil, e
	}
	if e := validateDiffusionReview(f, m); e != nil {
		return nil, e
	}
	if base == "" {
		if m["_api_local_only"] == true {
			return nil, noAccess
		}
		origin, e := s.modelOrigin(r, id, str(m, "hub_source"))
		if e != nil {
			return nil, e
		}
		x, e := origin.manifest(r.Context())
		if e != nil {
			return nil, e
		}
		files, e := pipelineFiles(x, f.name, h3)
		if e != nil {
			return nil, e
		}
		if !revision.MatchString(x.SHA) {
			return nil, errors.New("未获得可固定的模型版本")
		}
		if grant, _ := m["_code_review"].(*codeReview); grant != nil && grant.Revision != x.SHA {
			return nil, errReview
		}
		names := make([]string, len(files))
		for i, file := range files {
			names[i] = file.Name
		}
		size := planSize(files)
		out["total_bytes"], out["required_bytes"] = size, size
		out["revision"], out["hub_source"] = x.SHA, origin.source
		out["entries"] = []M{{"repo_id": id, "files": names, "bytes": size}}
		if model == nil {
			return out, nil
		}
		if m["download"] != true || str(m, "revision") != x.SHA || str(m, "hub_source") != origin.source ||
			encode(m["download_files"]) != encode(names) {
			return nil, errors.New("模型版本或依赖已变化，请重新检查并确认下载")
		}
		scope := fmt.Sprintf("@pipeline-%x", sha256.Sum256([]byte(strings.Join(names, "\x00"))))
		d, shared, e := s.startDownload(origin, id, scope, "", "", "media", "", x.SHA, names)
		if e != nil {
			return nil, e
		}
		if e = s.awaitMedia(r.Context(), load, d, shared); e != nil {
			return nil, e
		}
		base = s.cachedPipeline(id)
		if base == "" || filepath.Base(base) != x.SHA {
			return nil, errors.New("未找到本次下载的模型版本")
		}
	}
	size, e := localPipelineSize(base)
	if e != nil {
		return nil, e
	}
	out["required_bytes"] = size
	if model != nil {
		model.exe, model.path, model.family = "diffusers", base, f.name
		model.review, _ = m["_code_review"].(*codeReview)
		model.loras = list(m["loras"])
		model.memory = str(m, "memory_mode")
		model.h3Task = h3
		model.tuning = opts
	}
	return out, nil
}

func (s *Service) awaitMedia(ctx context.Context, load *mediaLoad, d *download, shared bool) error {
	s.media.mu.Lock()
	load.download = d
	s.media.mu.Unlock()
	select {
	case <-ctx.Done():
		if !shared {
			d.cancel()
		}
		return ctx.Err()
	case <-d.done:
		if d.state == "complete" {
			return nil
		}
		if d.problem != "" {
			return errors.New(d.problem)
		}
		return errors.New("模型下载已取消")
	}
}

func (s *Service) runDiffusers(
	ctx context.Context,
	model mediaModel,
	kind, dir string,
	m M,
	progress func(M),
) (string, error) {
	f := renderFamily(model.family)
	if f.name == "" || pipelineKind(f) != kind || diffusionIndex(model.path) == "" {
		return "", errors.New("请重新加载 Diffusers 管线")
	}
	width, height := num(m, "width"), num(m, "height")
	if width == 0 && height == 0 {
		width, height = f.resolution, f.resolution
	}
	if width < 64 || height < 64 || width%f.multiple != 0 || height%f.multiple != 0 {
		return "", fmt.Errorf("此模型宽高至少 64，须为 %d 的倍数", f.multiple)
	}
	file := join(dir, "result.png")
	cfg := M{
		"model_family":    f.name,
		"_pipeline":       f.pipeline,
		"_video":          f.video(),
		"base_model":      model.path,
		"memory_mode":     model.memory,
		"width":           width,
		"height":          height,
		"seed":            num(m, "seed"),
		"prompt":          str(m, "prompt"),
		"negative_prompt": str(m, "negative_prompt"),
		"steps":           num(m, "steps"),
		"guidance":        m["guidance"],
		"strength":        mediaFloat(m, "strength", .7),
	}
	maps.Copy(cfg, model.tuning)
	if e := s.visualPrompt(m, cfg, f); e != nil {
		return "", e
	}
	if strings.HasPrefix(f.name, "cosmos3-") {
		if s.member != nil || s.cosmosStatus()["ready"] != true {
			return "", errors.New("请先安装并下载 Cosmos 安全检查组件")
		}
		cfg["_guardrail"] = cosmosAddon.path(s)
	}
	if model.review != nil {
		cfg["_code_review"] = model.review
		cfg["base_model"] = model.id
		cfg["trust_remote_code"] = true
	}
	loras := list(m["loras"])
	if f.video() {
		if err := s.checkVideoDevice(); err != nil {
			return "", err
		}
		loras = model.loras
		n := num(m, "num_frames")
		if n == 0 {
			n = num(renderDefaults(f), "num_frames")
		}
		maxFrames := num(renderDefaults(f), "max_num_frames")
		if n < f.first || n > maxFrames || (n-f.first)%f.cadence != 0 {
			return "", fmt.Errorf("视频帧数须从 %d 起，每次增加 %d，最多 %d 帧", f.first, f.cadence, maxFrames)
		}
		cfg["h3_task"] = model.h3Task
		cfg["num_frames"] = n
		cfg["fps"] = num(m, "fps")
		if err := stageVideo(ctx, model, dir, m, cfg); err != nil {
			return "", err
		}
		file = join(dir, "result.mp4")
	}
	cfg["output"] = file
	if len(loras) > 16 {
		return "", errors.New("单次可加载至多 16 个适配器")
	}
	for _, v := range loras {
		p := str(obj(v), "id")
		weight := mediaFloat(obj(v), "weight", 1)
		if checkMediaWeight(p, false) != nil || gguf(p) || weight < 0 || weight > 2 {
			return "", errors.New("请选择本地 SafeTensors LoRA，权重在 0 到 2 之间")
		}
	}
	cfg["loras"] = loras
	frame := func(raw string) (string, error) {
		item, err := mediaReference(raw, "reference", randomID())
		if err != nil {
			return "", err
		}
		return mediaTemp(dir, item.name, bytes.NewReader(item.data), mediaPictureMax)
	}
	if err := tunePipeline(f, m, cfg, frame); err != nil {
		return "", err
	}
	init, mask := str(m, "init_image"), str(m, "mask_image")
	if mask != "" && init == "" {
		return "", errors.New("蒙版需要原图")
	}
	if str(m, "workflow") == "outpaint" {
		var e error
		init, mask, e = mediaOutpaint(init, width, height)
		if e != nil {
			return "", e
		}
	}
	for k, v := range map[string]string{"image": init, "mask_image": mask, "first_frame": str(m, "first_frame"), "last_frame": str(m, "last_frame")} {
		if v != "" {
			p, e := frame(v)
			if e != nil {
				return "", e
			}
			cfg[k] = p
		}
	}
	refs := []string{}
	for _, v := range list(m["reference_images"]) {
		raw, _ := v.(string)
		p, e := frame(raw)
		if e != nil {
			return "", e
		}
		refs = append(refs, p)
	}
	cfg["reference_images"] = refs
	trial, _ := m["_experiment"].(*renderExperiment)
	if trial != nil {
		cfg["benchmark"] = trial.benchmark
		if trial.batch != nil {
			cfg["batch"] = trial.batch
		}
	}
	if m["fused_guidance"] == true {
		if !strings.HasPrefix(f.name, "wan") {
			return "", errors.New("合并引导仅适用于 Wan")
		}
		cfg["fused_guidance"] = true
	}
	result, err := s.runWorker(ctx, "render", cfg, nil, func(event M) error {
		if progress != nil {
			progress(event)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if trial != nil {
		trial.response = result
		if trial.benchmark {
			return "", nil
		}
	}
	if f.video() {
		if num(result, "width") <= 0 || num(result, "height") <= 0 || num(result, "num_frames") < 1 ||
			num(result, "fps") < 1 {
			return "", errors.New("未生成有效视频")
		}
		m["_video_meta"] = result
	}
	return file, nil
}
