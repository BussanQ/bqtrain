package native

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type mediaModel struct {
	tuning                 M
	id, token, exe, path   string
	args                   []string
	loras                  []any
	family, memory, h3Task string
	review                 *codeReview
}

type mediaLoad struct {
	token    string
	cancel   context.CancelFunc
	download *download
	err      error
}

type mediaPreset struct {
	id, name, kind, family, file, vae, encoder string
}

var mediaPresets = []mediaPreset{
	{
		"stable-diffusion-v1-5/stable-diffusion-v1-5",
		"Stable Diffusion 1.5",
		"image",
		"sd15",
		"v1-5-pruned-emaonly.safetensors",
		"",
		"",
	},
	{"stabilityai/stable-diffusion-xl-base-1.0", "SDXL Base 1.0", "image", "sdxl", "sd_xl_base_1.0.safetensors", "", ""},
	{
		"Comfy-Org/Wan_2.1_ComfyUI_repackaged",
		"Wan 2.1 文生视频 1.3B",
		"video",
		"wan",
		"split_files/diffusion_models/wan2.1_t2v_1.3B_fp16.safetensors",
		"split_files/vae/wan_2.1_vae.safetensors",
		"split_files/text_encoders/umt5_xxl_fp8_e4m3fn_scaled.safetensors",
	},
}

const systemSpeech = "macOS 系统语音"

func (s *Service) mediaCatalog(audioOnly bool) M {
	out := []M{}
	if mediaBinary("say") != "" {
		out = append(
			out,
			M{
				"id":           systemSpeech,
				"kind":         "audio",
				"display_name": systemSpeech,
				"task":         "tts",
				"workflows":    []string{"speak"},
				"family":       "say",
				"downloaded":   true,
			},
		)
	}
	for _, id := range whisperNames {
		out = append(
			out,
			M{
				"id":           id,
				"kind":         "audio",
				"display_name": "Whisper " + id,
				"family":       "whisper",
				"task":         "asr",
				"workflows":    []string{"transcribe"},
			},
		)
	}
	out = append(out, s.audioPackagesCatalog()...)
	if !audioOnly {
		out = append(out, s.visualCatalog()...)
	}
	if s.member != nil {
		grant, e := s.member.grant()
		out = slices.DeleteFunc(out, func(row M) bool {
			id := str(row, "id")
			if filepath.IsAbs(id) || id == systemSpeech {
				return false
			}
			if row["engine"] == "audiocpp" {
				id = audioRepo
			}
			if row["family"] == "whisper" {
				id, _, _ = speechFiles(id, "gguf", "")
			}
			return e != nil || !grant.allowsModel("", id)
		})
	}
	return M{"models": out, "native": true}
}

func (s *Service) visualCatalog() []M {
	var out []M

	for _, v := range mediaPresets {
		item := M{"id": v.id, "display_name": v.name, "kind": v.kind, "family": v.family, "filename": v.file}
		if file := s.cachedMedia(v.id, v.file); file != "" {
			item["downloaded"] = true
		}
		out = append(out, item)
	}
	out = append(out, s.pipelineCatalog()...)
	for _, w := range s.inventory() {
		if w.format == "diffusers" && !w.partial {
			if f := detectRenderFamily(w.path); f.name != "" && diffusionIndex(w.path) != "" {
				out = append(
					out,
					M{
						"id":           w.path,
						"display_name": filepath.Base(w.path),
						"engine":       "diffusers",
						"family":       f.name,
						"kind":         pipelineKind(f),
						"downloaded":   true,
					},
				)
			}
		}
		if w.partial || w.format == "adapter" || w.format == "diffusers" {
			continue
		}
		for _, path := range w.parts {
			if !isMediaWeight(path) || weightShard.MatchString(filepath.Base(path)) || gguf(path) && path != w.path {
				continue
			}
			base := strings.ToLower(filepath.Base(path))
			name := strings.ToLower(w.repo + "/" + base)
			if strings.Contains(name, "controlnet") || strings.Contains(name, "lora") || strings.Contains(base, "vae") ||
				strings.Contains(base, "clip_") ||
				strings.Contains(base, "t5") {
				continue
			}
			var kind string
			switch {
			case strings.Contains(name, "video"), strings.Contains(name, "wan2"), strings.Contains(name, "ltx-"):
				kind = "video"
			case strings.Contains(name, "stable-diffusion"),
				strings.Contains(name, "sdxl"),
				strings.Contains(name, "flux"),
				strings.Contains(name, "-image"):
				kind = "image"
			default:
				continue
			}
			size := w.size
			if path != w.path {
				if info, err := os.Stat(path); err == nil {
					size = info.Size()
				}
			}
			out = append(
				out,
				M{
					"id":           path,
					"display_name": filepath.Base(path),
					"kind":         kind,
					"family":       "sd_cpp",
					"size_bytes":   size,
					"downloaded":   true,
				},
			)
		}
	}

	return out
}
func (s *Service) mediaAdapters(control bool) M {
	key := "loras"
	if control {
		key = "controlnets"
	}
	items := []M{}
	if !control {
		data, _ := rows(s.db, "SELECT record AS run_json FROM bq_train_runs WHERE media=1 ORDER BY started DESC")
		for _, v := range data {
			run := obj(v["run"])
			path := str(run, "lora_path")
			if info, e := os.Stat(path); e == nil && info.Mode().IsRegular() {
				items = append(
					items,
					M{
						"id":             path,
						"source":         "local",
						"display_name":   filepath.Base(filepath.Dir(path)),
						"format":         "safetensors",
						"families":       []string{str(run, "family")},
						"size_bytes":     info.Size(),
						"weight_default": 1,
					},
				)
			}
		}
	}
	for _, w := range s.inventory() {
		for _, f := range w.parts {
			base := strings.ToLower(w.repo + "/" + filepath.Base(w.path) + "/" + filepath.Base(f))
			if control && !strings.Contains(base, "controlnet") ||
				!control && !strings.Contains(base, "lora") && w.format != "adapter" {
				continue
			}
			if isMediaWeight(f) {
				items = append(items, M{"id": f, "display_name": filepath.Base(f), "weight_default": 1})
			}
		}
	}
	return M{key: items}
}

func isMediaWeight(file string) bool {
	ext := strings.ToLower(filepath.Ext(file))
	return ext == ".gguf" || ext == ".safetensors"
}

func (s *Service) cachedMedia(repo, file string) string {
	if !validRepo(repo) || !safeFile(file) {
		return ""
	}
	for _, dir := range s.caches() {
		if !filepath.IsAbs(dir) {
			continue
		}
		base := join(dir, "models--"+strings.ReplaceAll(repo, "/", "--"))
		main, err := os.Open(join(base, "refs/main"))
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(main, 128))
		main.Close()
		ref := strings.TrimSpace(string(b))
		if err != nil || !revision.MatchString(ref) {
			continue
		}
		path := join(base, "snapshots", ref, file)
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && st.Size() > 8 {
			return path
		}
	}
	return ""
}

var whisperNames = []string{"tiny", "base", "small", "large-v3-turbo", "large-v3"}

func (s *Service) whisperPath(model string) string {
	if s.member != nil {
		repo, _, err := speechFiles(model, "gguf", "")
		g, e := s.member.grant()
		if err != nil || e != nil || !g.allowsModel("", repo) {
			return ""
		}
	}
	if filepath.IsAbs(model) && strings.EqualFold(filepath.Ext(model), ".bin") {
		return model
	}
	repo, files, err := speechFiles(model, "gguf", "")
	if err != nil || len(files) != 1 {
		return ""
	}
	if path := s.cachedMedia(repo, files[0]); path != "" {
		return path
	}
	return s.cachedMedia("ggerganov/whisper.cpp", "ggml-"+model+".bin")
}

func checkMediaWeight(path string, whisper bool) error {
	bad := errors.New("模型文件格式错误，请选择有效的本地权重")
	if !filepath.IsAbs(path) || !whisper && !isMediaWeight(path) {
		return bad
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 8 {
		return bad
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var b [9]byte
	if _, err = io.ReadFull(f, b[:]); err != nil {
		return bad
	}
	if whisper {
		if string(b[:4]) != "lmgg" && string(b[:4]) != "ggml" {
			return errors.New("请选择 whisper.cpp 的 ggml .bin 模型")
		}
	} else if gguf(path) {
		if string(b[:4]) != "GGUF" {
			return bad
		}
	} else if length := binary.LittleEndian.Uint64(b[:8]); length < 2 || length > uint64(info.Size()-8) || b[8] != '{' {
		return bad
	}
	return nil
}

func (s *Service) selectedMedia(kind string) mediaModel {
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	return s.media.models[kind]
}

func (s *Service) mediaStatus(kind string) M {
	model := s.selectedMedia(kind)
	result := M{
		"native":          true,
		"loaded":          model.id != "",
		"engine":          model.exe,
		"load_id":         model.token,
		"repo_id":         model.id,
		"display_repo_id": model.id,
		"on_demand":       true,
	}
	if kind != "audio" {
		result["cards"] = s.training.cards
		result["backend"] = s.training.device
		result["tuning"] = model.tuning
	}
	if kind == "video" {
		result["defaults"] = M{
			"num_frames":          81,
			"fps":                 16,
			"default_resolution":  []int{832, 480},
			"resolution_multiple": 16,
		}
	}
	if model.exe == "diffusers" {
		f := renderFamily(model.family)
		result["family"] = f.name
		result["defaults"] = renderDefaults(f)
		result["h3_task"] = model.h3Task
		result["memory_mode"] = model.memory
	}
	if kind == "audio" {
		result["is_audio"] = model.id != ""
		result["model_identifier"] = model.id
		result["audio_workflows"] = []string{"speak"}
		result["available"] = s.audioCLI() != ""
		if spec := audioSpec(model.id); spec.name != "" {
			result["audio_workflows"] = strings.Fields(spec.flows)
			result["audio_options"] = model.tuning
			result["device"] = model.memory
			result["family"] = model.family
		}
	}
	return result
}

func (s *Service) mediaProgress(kind string) M {
	h := &s.media
	h.mu.Lock()
	load := h.loads[kind]
	if load == nil {
		h.mu.Unlock()
		return M{"phase": "ready"}
	}
	d, err := load.download, load.err
	h.mu.Unlock()
	if err != nil {
		return M{"phase": "error", "error": err.Error()}
	}
	if d == nil {
		return M{"phase": "loading"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return M{"phase": "downloading", "expected_bytes": d.total, "downloaded_bytes": d.bytes}
}

func (s *Service) unloadMedia(kind, expected, model string) (M, error) {
	h := &s.media
	h.mu.Lock()
	defer h.mu.Unlock()
	if l := h.loads[kind]; l != nil && l.token == expected {
		l.cancel()
		delete(h.loads, kind)
		return M{"cancelled": true}, nil
	}
	old := h.models[kind]
	if expected != "" && old.token != expected || model != "" && old.id != model {
		return nil, errors.New("当前媒体模型已变更")
	}
	delete(h.models, kind)
	return M{"loaded": false}, nil
}

type mediaSelection struct {
	repo, local, main, encoder, vae, clip string
}

func selectMediaWeights(kind string, m M) (mediaSelection, error) {
	id := strings.TrimSpace(str(m, "model_path"))
	sel := mediaSelection{
		main:    str(m, "gguf_filename"),
		encoder: str(m, "text_encoder_file"),
		vae:     str(m, "vae_file"),
		clip:    str(m, "clip_l_file"),
	}
	switch {
	case filepath.IsAbs(id):
		sel.local = id
		if !isMediaWeight(id) && sel.main == "" {
			entries, err := os.ReadDir(id)
			if err != nil {
				return sel, err
			}
			for _, entry := range entries {
				if !entry.IsDir() && isMediaWeight(entry.Name()) {
					if sel.main != "" {
						return sel, errors.New("目录存在多份权重，请指定单文件路径")
					}
					sel.main = entry.Name()
				}
			}
		}
		if isMediaWeight(id) {
			sel.local, sel.main = filepath.Dir(id), filepath.Base(id)
		}
	case validRepo(id):
		sel.repo = id
		for _, p := range mediaPresets {
			if p.id != id || p.kind != kind {
				continue
			}
			if sel.main == "" {
				sel.main = p.file
			}
			if sel.main == p.file {
				if sel.encoder == "" {
					sel.encoder = p.encoder
				}
				if sel.vae == "" {
					sel.vae = p.vae
				}
			}
		}
	default:
		return sel, errors.New("请使用本地模型文件、目录或仓库 ID")
	}
	if !safeFile(sel.main) || !isMediaWeight(sel.main) {
		return sel, errors.New("请在加载选项指定 .gguf 或 .safetensors 单文件权重")
	}
	for _, file := range []string{sel.encoder, sel.vae, sel.clip} {
		if file != "" && (!isMediaWeight(file) || !filepath.IsAbs(file) && !safeFile(file)) {
			return sel, errors.New("无效的伴随权重文件")
		}
	}
	return sel, nil
}

func (s *Service) resolveMediaSelection(sel mediaSelection) (map[string]string, []string, error) {
	paths := map[string]string{}
	missing := []string{}
	for _, file := range []string{sel.main, sel.encoder, sel.vae, sel.clip} {
		if file == "" {
			continue
		}
		path := file
		if !filepath.IsAbs(file) {
			if sel.local != "" {
				path = join(sel.local, file)
			} else {
				path = s.cachedMedia(sel.repo, file)
				if path == "" {
					missing = append(missing, file)
					continue
				}
			}
		}
		if err := checkMediaWeight(path, false); err != nil {
			return nil, nil, err
		}
		paths[file] = path
	}
	return paths, missing, nil
}

func (s *Service) visualPlan(r *http.Request, kind string, m M) (M, error) {
	out := M{"total_bytes": 0, "required_bytes": 0, "entries": []M{}}
	if kind == "audio" {
		return s.audioModel(r, m, nil, nil)
	}
	if s.usePipeline(m) {
		return s.pipelinePlan(r, kind, m, nil, nil)
	}
	sel, err := selectMediaWeights(kind, m)
	if err != nil {
		return nil, err
	}
	paths, missing, err := s.resolveMediaSelection(sel)
	if err != nil {
		return nil, err
	}
	var local int64
	for _, p := range paths {
		if info, e := os.Stat(p); e == nil {
			local += info.Size()
		}
	}
	out["required_bytes"] = local
	if mediaBinary("sd-cli") == "" {
		out["incompatible_reason"] = "请先配置独立 sd-cli 或选择媒体提供商"
	}
	if len(missing) > 0 {
		o, e := s.modelOrigin(r, sel.repo, "")
		if e != nil {
			return nil, e
		}
		x, e := o.manifest(r.Context())
		if e != nil {
			return nil, e
		}
		files, e := x.plan("@media", "", missing)
		if e != nil {
			return nil, e
		}
		n := planSize(files)
		out["total_bytes"], out["required_bytes"] = n, n+local
		out["revision"], out["hub_source"] = x.SHA, o.source
		out["entries"] = []M{{"repo_id": sel.repo, "files": missing, "bytes": n}}
	}
	return out, nil
}

func (s *Service) prepareVisual(r *http.Request, kind string, m M, load *mediaLoad, model *mediaModel) error {
	if s.usePipeline(m) {
		plan, err := s.pipelinePlan(r, kind, m, load, model)
		if err != nil {
			return err
		}
		return s.checkMediaMemory(r, int64(num(plan, "required_bytes")), m)
	}
	if mediaBinary("sd-cli") == "" {
		return errors.New("请将独立 sd-cli 放入 BQTRAIN_MEDIA_BIN 或系统 PATH，也可选择媒体提供商")
	}
	if kind == "video" && (mediaBinary("ffprobe") == "" || mediaBinary("ffmpeg") == "") {
		return errors.New("本机视频需要 FFmpeg 和 ffprobe")
	}
	sel, err := selectMediaWeights(kind, m)
	if err != nil {
		return err
	}
	paths, missing, err := s.resolveMediaSelection(sel)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		if !revision.MatchString(str(m, "revision")) || m["download"] != true {
			return errors.New("缺少模型文件，请先检查依赖并确认下载")
		}
		allowed := list(m["download_files"])
		for _, name := range missing {
			if !slices.Contains(allowed, any(name)) {
				return errors.New("所需文件已经变化，请重新检查依赖并确认下载")
			}
		}
		o, e := s.modelOrigin(r, sel.repo, str(m, "hub_source"))
		if e != nil {
			return e
		}
		scope := fmt.Sprintf("@media-%x", sha256.Sum256([]byte(strings.Join(missing, "\x00"))))
		d, shared, e := s.startDownload(o, sel.repo, scope, "", "", "media", "", str(m, "revision"), missing)
		if e != nil {
			return e
		}
		if err := s.awaitMedia(r.Context(), load, d, shared); err != nil {
			return err
		}
		paths, missing, err = s.resolveMediaSelection(sel)
		if err != nil {
			return err
		}
		if len(missing) != 0 {
			return errors.New("未找到刚下载的媒体模型，请刷新模型库")
		}
	}
	var total int64
	for _, file := range paths {
		if st, e := os.Stat(file); e == nil {
			total += st.Size()
		}
	}
	if e := s.checkMediaMemory(r, total, m); e != nil {
		return e
	}
	model.path = paths[sel.main]
	model.exe = "sd-cli"
	flag := "--model"
	if gguf(sel.main) || sel.encoder != "" || sel.vae != "" || kind == "video" {
		flag = "--diffusion-model"
	}
	model.args = []string{flag, model.path}
	for _, pair := range [][2]string{{"--vae", sel.vae}, {"--clip_l", sel.clip}} {
		if pair[1] != "" {
			model.args = append(model.args, pair[0], paths[pair[1]])
		}
	}
	if sel.encoder != "" {
		typeName := str(m, "text_encoder_type")
		if typeName == "" {
			typeName = "llm"
			lower := strings.ToLower(sel.encoder)
			if strings.Contains(lower, "t5") {
				typeName = "t5xxl"
			}
		}
		if !slices.Contains([]string{"llm", "clip_l", "clip_g", "t5xxl", "qwen2vl"}, typeName) {
			return errors.New("不支持该文本编码器类型")
		}
		model.args = append(model.args, "--"+typeName, paths[sel.encoder])
	}
	switch str(m, "memory_mode") {
	case "low_vram":
		model.args = append(model.args, "--offload-to-cpu", "--vae-tiling", "--clip-on-cpu")
	case "balanced":
		model.args = append(model.args, "--vae-tiling")
	case "fast":
		model.args = append(model.args, "--diffusion-fa")
	}
	model.loras = list(m["loras"])
	return nil
}

func (s *Service) loadMedia(r *http.Request, kind string, m M) (M, error) {
	model := mediaModel{id: strings.TrimSpace(str(m, "model_path")), token: str(m, "load_token")}
	if kind == "stt" {
		model.id = str(m, "model")
	}
	if model.token == "" {
		model.token = randomID()
	}
	ctx, stop, err := s.mediaTask(r.Context(), model.token, "")
	if err != nil {
		return nil, err
	}
	defer stop()
	var cancel context.CancelFunc
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	load := &mediaLoad{token: model.token, cancel: cancel}
	h := &s.media
	h.mu.Lock()
	if current := h.loads[kind]; current != nil && current.err == nil {
		h.mu.Unlock()
		return nil, errors.New("已有媒体模型正在准备中")
	}
	h.loads[kind] = load
	h.mu.Unlock()
	switch kind {
	case "audio":
		_, err = s.audioModel(r.WithContext(ctx), m, load, &model)
	case "stt":
		err = s.prepareSpeech(m, &model, false)
	default:
		err = s.prepareVisual(r.WithContext(ctx), kind, m, load, &model)
	}
	h.mu.Lock()
	if err == nil && (h.loads[kind] != load || ctx.Err() != nil) {
		err = context.Canceled
	}
	load.err = err
	if err == nil {
		h.models[kind] = model
		delete(h.loads, kind)
	}
	h.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return s.mediaStatus(kind), nil
}
