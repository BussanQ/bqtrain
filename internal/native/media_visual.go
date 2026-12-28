package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

func validateVisual(kind string, m M) error {
	if text := strings.TrimSpace(str(m, "prompt")); text == "" || len(text) > 64<<10 ||
		len(str(m, "negative_prompt")) > 64<<10 {
		return errors.New("请检查提示词长度")
	}
	w, h := num(m, "width"), num(m, "height")
	if (w != 0 || h != 0) && (w < 16 || w > 6272 || h < 16 || h > 6272 || w*h > 40_000_000) {
		return errors.New("无效的图片尺寸")
	}
	if kind == "video" &&
		(w > 2048 || h > 2048 || num(m, "num_frames") < 0 || num(m, "num_frames") > 1024 || num(m, "fps") < 0 || num(m, "fps") > 120) {
		return errors.New("视频尺寸或帧率超出范围")
	}
	if num(m, "batch_size") < 0 || num(m, "batch_size") > 32 || num(m, "steps") < 0 || num(m, "steps") > 100 ||
		mediaFloat(m, "guidance", 0) < 0 ||
		mediaFloat(m, "guidance", 0) > 50 {
		return errors.New("批量、步数或引导强度超出范围")
	}
	for _, k := range []string{"flow_shift", "audio_flow_shift", "shift", "base_shift", "max_shift"} {
		if e := visualRange(m, k, .0001, 100, false); e != nil {
			return e
		}
	}
	for _, k := range []string{"cfg_rescale", "variation_strength", "cfg_interval_end", "strength"} {
		if e := visualRange(m, k, 0, 1, false); e != nil {
			return e
		}
	}
	for _, item := range []struct {
		key       string
		low, high float64
	}{{"layers", 1, 12}, {"clip_skip", 0, 24}, {"mask_blur", 0, 128}, {"inpaint_padding", 0, 1024}, {"variation_seed", 0, 4294967295}} {
		if e := visualRange(m, item.key, item.low, item.high, true); e != nil {
			return e
		}
	}
	if e := visualRange(m, "guidance_2", 0, 20, false); e != nil {
		return e
	}
	if str(m, "provider_id") != "" && str(m, "model") == "" {
		return errors.New("请选择提供商的媒体模型")
	}
	for _, key := range []string{"reference_images", "reference_videos", "reference_audios", "loras"} {
		if len(list(m[key])) > 16 {
			return errors.New("参考素材或适配器过多")
		}
	}
	return nil
}

func mediaVisualMeta(model mediaModel, m M) M {
	meta := M{
		"model":    model.id,
		"prompt":   str(m, "prompt"),
		"workflow": m["workflow"],
		"engine":   model.exe,
		"steps":    m["steps"],
		"guidance": m["guidance"],
		"seed":     m["seed"],
	}
	if str(m, "provider_id") != "" {
		meta["model"], meta["engine"] = str(m, "model"), "provider"
		meta["steps"], meta["guidance"], meta["seed"] = nil, nil, nil
	} else {
		for _, k := range []string{"negative_prompt", "sampler", "schedule_type", "strength", "flow_shift", "audio_flow_shift", "guidance_2", "continuation_keep", "reference_image_size", "enable_sound", "clip_skip", "cfg_rescale"} {
			if m[k] != nil {
				meta[k] = m[k]
			}
		}
	}
	return meta
}

// Store re-encoded raster pixels only. Neither third-party PNG metadata nor
// inline service URLs can become part of the local gallery.
func renderMediaPNG(src []byte) ([]byte, int, int, error) {
	img, err := decodeMediaImage(src)
	if err != nil {
		return nil, 0, 0, err
	}
	b, err := encodeMediaPNG(img)
	return b, img.Bounds().Dx(), img.Bounds().Dy(), err
}

func (s *Service) recipeImage(parent context.Context, m M) ([]byte, error) {
	if !s.owner() {
		return nil, noAccess
	}
	ctx, done, err := s.mediaTask(parent, "", str(m, "provider_id"))
	if err != nil {
		return nil, err
	}
	defer done()
	m = maps.Clone(m)
	m["batch_size"] = 1
	if err = validateVisual("image", m); err != nil {
		return nil, err
	}
	var raw []byte
	if id := str(m, "provider_id"); id != "" {
		c, err := s.mediaProvider(id, str(m, "model"))
		if err != nil {
			return nil, err
		}
		images, err := c.generateImages(ctx, m)
		if err != nil {
			return nil, err
		}
		raw = images[0]
	} else {
		model := s.selectedMedia("image")
		if model.id == "" || str(m, "model") != "" && m["model"] != model.id {
			return nil, errors.New("请先在多媒体页面选用对应的图片模型")
		}
		raw, err = s.localImage(ctx, model, m, nil)
		if err != nil {
			return nil, err
		}
	}
	b, _, _, err := renderMediaPNG(raw)
	return b, err
}

func (s *Service) renderImages(ctx context.Context, model mediaModel, m M, update func(M)) ([]M, error) {
	if m["xy"] != nil {
		return s.renderGrid(ctx, model, m, update)
	}
	count := max(1, num(m, "batch_size"))
	entries := []M{}
	var batch *renderBatch
	var stage string
	if m["combine_batch"] == true {
		var err error
		if err = batchEligible(model, m); err != nil {
			return nil, err
		}
		batch, err = newImageBatch(m, count)
		if err != nil {
			return nil, err
		}
		stage, err = os.MkdirTemp("", "bq-batch-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(stage)
		req := maps.Clone(m)
		trial := &renderExperiment{batch: batch}
		req["_experiment"] = trial
		req["seed"] = batch.Seeds[0]
		if _, err = s.runSD(ctx, model, "image", stage, req, update); err != nil {
			return nil, err
		}
		if num(trial.response, "count") != count {
			return nil, errors.New("合批输出数量异常")
		}
	}
	var remote [][]byte
	if provider := str(m, "provider_id"); provider != "" {
		c, err := s.mediaProvider(provider, str(m, "model"))
		if err != nil {
			return nil, err
		}
		remote, err = c.generateImages(ctx, m)
		if err != nil {
			return nil, err
		}
		count = len(remote)
	}
	ok := false
	defer func() {
		if !ok {
			for _, entry := range entries {
				s.deleteMedia("image", str(entry, "id"))
			}
		}
	}()
	for i := 0; i < count; i++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		request := maps.Clone(m)
		var raw []byte
		if batch != nil {
			request["prompt"], request["seed"] = batch.Prompts[i], batch.Seeds[i]
			var e error
			raw, e = readMediaOutput(join(stage, fmt.Sprintf("batch-%02d.png", i)), mediaPictureMax)
			if e != nil {
				return nil, e
			}
		} else if remote == nil {
			if prompts := list(m["prompts"]); i < len(prompts) {
				request["prompt"] = prompts[i]
			}
			if seeds := list(m["seeds"]); i < len(seeds) {
				request["seed"] = seeds[i]
			} else if mediaFloat(m, "seed", -1) >= 0 {
				request["seed"] = num(m, "seed") + i
			}
			if mediaFloat(request, "seed", -1) < 0 {
				request["seed"] = rand.IntN(2147483647)
			}
			var err error
			raw, err = s.localImage(ctx, model, request, func(info M) {
				info["fraction"] = (float64(i) + mediaFloat(info, "fraction", 0)) / float64(count)
				update(info)
			})
			if err != nil {
				return nil, err
			}
		} else {
			raw = remote[i]
		}
		if request["detailer"] != nil && remote == nil {
			improved, e := s.improveImage(ctx, model, request, raw, update)
			if e != nil {
				return nil, e
			}
			raw = improved
		}
		data, width, height, err := renderMediaPNG(raw)
		if err != nil {
			return nil, err
		}
		meta := mediaVisualMeta(model, request)
		if request["_detail_count"] != nil {
			meta["detail_count"] = request["_detail_count"]
		}
		if batch != nil {
			meta["batch_size"], meta["batch_index"], meta["coalesced_batch_size"] = count, i, count
		}
		if m["_cell"] != nil {
			meta["cell"] = m["_cell"]
		}
		meta["width"], meta["height"] = width, height
		entry, err := s.saveMedia(ctx, "image", meta, bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
		if layers, ok := request["_generated_layers"].([][]byte); ok {
			for n, b := range layers {
				raw, w, h, e := renderMediaPNG(b)
				if e != nil {
					return nil, e
				}
				child := maps.Clone(meta)
				child["layer_index"], child["layer_count"], child["composite_id"] = n+1, len(layers), entry["id"]
				child["width"], child["height"] = w, h
				child["prompt"] = fmt.Sprintf("图层 %d/%d · %s", n+1, len(layers), str(meta, "prompt"))
				item, e := s.saveMedia(ctx, "image", child, bytes.NewReader(raw))
				if e != nil {
					return nil, e
				}
				entries = append(entries, item)
			}
		}
		progress := M{"step": i + 1, "total_steps": count, "fraction": float64(i+1) / float64(count)}
		if m["live_preview"] == true && i+1 < count {
			if preview, e := mediaThumb(bytes.NewReader(data), 480); e == nil {
				progress["preview"] = base64.StdEncoding.EncodeToString(preview)
			}
		}
		update(progress)
		if endRequested(ctx) {
			break
		}
	}
	ok = true
	return entries, nil
}

func (s *Service) renderVideo(ctx context.Context, model mediaModel, m M, update func(M)) ([]M, error) {
	dir, err := os.MkdirTemp("", "bq-video-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	var file string
	if id := str(m, "provider_id"); id != "" {
		c, err := s.mediaProvider(id, str(m, "model"))
		if err != nil {
			return nil, err
		}
		file, err = c.generateVideo(ctx, m, dir, func(f float64) { update(M{"fraction": f}) })
		if err != nil {
			return nil, err
		}
	} else {
		if mediaFloat(m, "seed", -1) < 0 {
			m["seed"] = rand.IntN(2147483647)
		}
		file, err = s.runSD(ctx, model, "video", dir, m, update)
		if err != nil {
			return nil, err
		}
		if model.exe == "diffusers" {
			meta := mediaVisualMeta(model, m)
			rec, e := s.saveEncodedVideo(ctx, meta, obj(m["_video_meta"]), file)
			if e != nil {
				return nil, e
			}
			return []M{rec}, nil
		}
		update(M{"phase": "encoding"})
		file, err = mediaMP4(ctx, dir, file)
		if err != nil {
			return nil, err
		}
	}
	rec, err := s.saveMediaVideo(ctx, mediaVisualMeta(model, m), dir, file)
	if err != nil {
		return nil, err
	}
	return []M{rec}, nil
}

func mediaMP4(ctx context.Context, dir, path string) (string, error) {
	dst := join(dir, "output.mp4")
	err := ffmpegMedia(
		ctx,
		dir,
		path,
		"-map",
		"0:v:0",
		"-map",
		"0:a:0?",
		"-c:v",
		"libx264",
		"-pix_fmt",
		"yuv420p",
		"-c:a",
		"aac",
		"-movflags",
		"+faststart",
		"-fs",
		strconv.Itoa(mediaVideoMax+65536),
		dst,
	)
	return dst, err
}

func (s *Service) localImage(ctx context.Context, model mediaModel, m M, progress func(M)) ([]byte, error) {
	dir, err := os.MkdirTemp("", "bq-picture-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err = s.prepareSource(ctx, model, m, progress); err != nil {
		return nil, err
	}
	output, err := s.runSD(ctx, model, "image", dir, m, progress)
	if err != nil {
		return nil, err
	}
	b, err := readMediaOutput(output, mediaPictureMax)
	if err != nil {
		return nil, err
	}
	if model.family == "qwen-layered" {
		files, e := filepath.Glob(join(dir, "layer-??.png"))
		if e != nil || len(files) == 0 || len(files) > 16 {
			return nil, errors.New("没有可用的分层结果")
		}
		data := make([][]byte, 0, len(files))
		for _, path := range files {
			b, e := readMediaOutput(path, mediaPictureMax)
			if e != nil {
				return nil, e
			}
			data = append(data, b)
		}
		m["_generated_layers"] = data
	}
	if hires := obj(m["hires"]); len(hires) > 0 {
		scale, denoise := mediaFloat(hires, "scale", 1.5), mediaFloat(hires, "denoise", 0.5)
		if scale < 1 || scale > 4 || denoise < 0 || denoise > 1 {
			return nil, errors.New("高分辨率修复参数无效")
		}
		img, e := decodeMediaImage(b)
		if e != nil {
			return nil, e
		}
		mult := max(8, renderFamily(model.family).multiple)
		w, h := int(float64(img.Bounds().Dx())*scale)/mult*mult, int(float64(img.Bounds().Dy())*scale)/mult*mult
		next := maps.Clone(m)
		next["width"], next["height"] = w, h
		if err = validateVisual("image", next); err != nil {
			return nil, err
		}
		if hires["steps"] != nil {
			next["steps"] = hires["steps"]
		}
		if hires["guidance"] != nil {
			next["guidance"] = hires["guidance"]
		}
		if e = validateVisual("image", next); e != nil {
			return nil, e
		}
		up, e := s.upscalePixels(ctx, img, w, h, str(hires, "upscaler"), progress)
		if e != nil {
			return nil, e
		}
		if denoise == 0 {
			return up, nil
		}
		next["init_image"], next["strength"] = base64.StdEncoding.EncodeToString(up), denoise
		delete(next, "mask_image")
		delete(next, "hires")
		delete(next, "localized_edit")
		delete(next, "workflow")
		delete(next, "reference_images")
		delete(next, "mask_blur")
		delete(next, "inpaint_only_masked")
		delete(next, "inpaint_padding")
		return s.localImage(ctx, model, next, progress)
	}
	return b, nil
}

var sdProgressRE = regexp.MustCompile(`(?:^|[| \t])([0-9]{1,4})\s*/\s*([0-9]{1,4})(?:[ \t]|$)`)

type sdProgress struct {
	update func(M)
}

func (p sdProgress) Write(b []byte) (int, error) {
	if p.update != nil {
		if matches := sdProgressRE.FindSubmatch(b); matches != nil {
			step, _ := strconv.Atoi(string(matches[1]))
			total, _ := strconv.Atoi(string(matches[2]))
			if total > 0 && step <= total {
				p.update(
					M{
						"phase":       "sampling",
						"step":        step,
						"total_steps": total,
						"fraction":    float64(step) / float64(total),
					},
				)
			}
		}
	}
	return len(b), nil
}

func (s *Service) runSD(ctx context.Context, model mediaModel, kind, dir string, m M, progress func(M)) (string, error) {
	if model.exe != "sd-cli" && model.exe != "diffusers" {
		return "", errors.New("请先在多媒体中选择本机模型")
	}
	if model.exe == "sd-cli" {
		if err := checkMediaWeight(model.path, false); err != nil {
			return "", err
		}
	}
	select {
	case s.media.gpu <- struct{}{}:
		defer func() { <-s.media.gpu }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	release, err := s.compute.reserve(ctx, kind, true, true, cancel)
	if err != nil {
		return "", err
	}
	defer release()
	if err = s.yieldChatForMedia(ctx); err != nil {
		return "", err
	}
	if model.exe == "diffusers" {
		return s.runDiffusers(ctx, model, kind, dir, m, progress)
	}
	args, err := sdArgs(ctx, dir, kind, model, m)
	if err != nil {
		return "", err
	}
	path := join(dir, "image.png")
	if kind == "video" {
		path = join(dir, "video.avi")
	}
	if err = mediaRun(ctx, dir, model.exe, nil, &sdProgress{progress}, append(args, "--output", path)...); err != nil {
		return "", err
	}
	return path, nil
}

func sdArgs(ctx context.Context, dir, kind string, model mediaModel, m M) ([]string, error) {
	text := str(m, "prompt")
	for _, v := range []string{text, str(m, "negative_prompt")} {
		low := strings.ToLower(strings.TrimSpace(v))
		if strings.Contains(low, "<lora:") || strings.HasPrefix(low, "@") || strings.HasPrefix(low, "--") ||
			strings.ContainsRune(v, '\x00') {
			return nil, errors.New("请通过 LoRA 选择器添加权重，提示词不能包含文件或命令选项")
		}
	}
	if strings.TrimSpace(text) == "" || len(text) > 64<<10 {
		return nil, errors.New("无效的提示词")
	}
	args := []string{"--mode", "img_gen"}
	if kind == "video" {
		args[1] = "vid_gen"
	}
	args = append(args, model.args...)
	loras := list(m["loras"])
	if kind == "video" {
		loras = model.loras
	}
	if len(loras) > 0 {
		base := ""
		for _, v := range loras {
			id := str(obj(v), "id")
			weight := mediaFloat(obj(v), "weight", 1)
			if weight < 0 || weight > 2 || checkMediaWeight(id, false) != nil {
				return nil, errors.New("请选择本地 LoRA 权重文件")
			}
			if base != "" && base != filepath.Dir(id) {
				return nil, errors.New("同一批次的 LoRA 请放在同一目录")
			}
			base = filepath.Dir(id)
			name := strings.TrimSuffix(filepath.Base(id), filepath.Ext(id))
			if strings.ContainsAny(name, "<>:\r\n") {
				return nil, errors.New("LoRA 文件名包含特殊字符")
			}
			text += fmt.Sprintf(" <lora:%s:%g>", name, weight)
		}
		args = append(args, "--lora-model-dir", base)
	}
	args = append(args, "--prompt", text)
	if neg := str(m, "negative_prompt"); neg != "" {
		args = append(args, "--negative-prompt", neg)
	}
	if num(m, "width") == 0 && kind == "video" {
		m["width"], m["height"] = 832, 480
	}
	for _, p := range [][2]string{{"width", "--width"}, {"height", "--height"}, {"steps", "--steps"}, {"seed", "--seed"}, {"num_frames", "--video-frames"}, {"fps", "--fps"}, {"clip_skip", "--clip-skip"}} {
		if m[p[0]] != nil {
			args = append(args, p[1], strconv.Itoa(num(m, p[0])))
		}
	}
	for _, p := range [][2]string{{"guidance", "--cfg-scale"}, {"strength", "--strength"}, {"flow_shift", "--flow-shift"}, {"audio_flow_shift", "--audio-flow-shift"}, {"cfg_rescale", "--cfg-rescale"}} {
		if m[p[0]] != nil {
			args = append(args, p[1], strconv.FormatFloat(mediaFloat(m, p[0], 0), 'g', -1, 64))
		}
	}
	for _, p := range [][2]string{{"sampler", "--sampling-method"}, {"schedule_type", "--scheduler"}} {
		if v := str(m, p[0]); v != "" {
			if !mediaID.MatchString(v) || strings.HasPrefix(v, "-") {
				return nil, errors.New("无效的采样参数")
			}
			args = append(args, p[1], v)
		}
	}
	frame := func(data, flag string) error {
		if data == "" {
			return nil
		}
		file, e := mediaReference(data, "reference", randomID())
		if e != nil {
			return e
		}
		path, e := mediaTemp(dir, file.name, bytes.NewReader(file.data), mediaPictureMax)
		if e != nil {
			return e
		}
		args = append(args, flag, path)
		return nil
	}
	if kind == "image" {
		init, mask := str(m, "init_image"), str(m, "mask_image")
		flag := "--init-img"
		if init == "" && mask != "" {
			return nil, errors.New("蒙版需要原图")
		}
		if init != "" {
			switch str(m, "workflow") {
			case "":
			case "edit":
				if mask == "" {
					flag = "--ref-image"
				}
			case "reference":
				if mask != "" {
					return nil, errors.New("参考模式不能同时使用蒙版")
				}
				flag = "--ref-image"
			case "outpaint":
				if mask != "" {
					return nil, errors.New("扩图模式自动生成蒙版，请移除自定义蒙版")
				}
				var err error
				init, mask, err = mediaOutpaint(init, num(m, "width"), num(m, "height"))
				if err != nil {
					return nil, err
				}
			default:
				return nil, errors.New("不支持的图片工作流")
			}
		}
		if err := frame(init, flag); err != nil {
			return nil, err
		}
		if err := frame(mask, "--mask"); err != nil {
			return nil, err
		}
	}
	if err := frame(str(m, "first_frame"), "--init-img"); err != nil {
		return nil, err
	}
	if err := frame(str(m, "last_frame"), "--end-img"); err != nil {
		return nil, err
	}
	for _, raw := range list(m["reference_images"]) {
		v, _ := raw.(string)
		if err := frame(v, "--ref-image"); err != nil {
			return nil, err
		}
	}
	if control := obj(m["controlnet"]); len(control) > 0 {
		id := str(control, "id")
		if checkMediaWeight(id, false) != nil || str(control, "image") == "" {
			return nil, errors.New("请选择有效的 ControlNet 模型和控制图")
		}
		args = append(args, "--control-net", id, "--control-strength", fmt.Sprint(mediaFloat(control, "strength", 1)))
		if control["control_type"] == "canny" {
			args = append(args, "--canny")
		}
		if err := frame(str(control, "image"), "--control-image"); err != nil {
			return nil, err
		}
	}
	if kind == "video" {
		var err error
		args, err = sdVideoReferences(ctx, dir, m, args)
		if err != nil {
			return nil, err
		}
	}
	return args, nil
}

func sdVideoReferences(ctx context.Context, dir string, m M, args []string) ([]string, error) {
	for _, raw := range list(m["reference_audios"]) {
		v, _ := raw.(string)
		b, err := mediaBase64(v, mediaSoundMax)
		if err != nil {
			return nil, err
		}
		wav, err := decodeMediaSound(ctx, b)
		if err != nil {
			return nil, err
		}
		path, err := mediaTemp(dir, randomID()+".wav", bytes.NewReader(wav.bytes()), mediaSoundMax)
		if err != nil {
			return nil, err
		}
		args = append(args, "--ref-audio", path)
	}
	references := slices.Clone(list(m["reference_videos"]))
	if continuation := str(m, "continuation_video"); continuation != "" {
		if m["first_frame"] != nil {
			return nil, errors.New("续写与首帧不可同时设置")
		}
		references = append(references, M{"video": continuation, "continuation": true})
	}
	for _, item := range references {
		b, err := mediaBase64(str(obj(item), "video"), mediaVideoMax)
		if err != nil {
			return nil, err
		}
		input, err := mediaTemp(dir, randomID()+".mp4", bytes.NewReader(b), mediaVideoMax)
		if err != nil {
			return nil, err
		}
		frames := join(dir, randomID())
		if err = os.Mkdir(frames, 0700); err != nil {
			return nil, err
		}
		if err = ffmpegMedia(ctx, dir, input, "-vf", "scale='min(960,iw)':-2", "-frames:v", "121", join(frames, "%04d.png")); err != nil {
			return nil, err
		}
		if obj(item)["continuation"] == true {
			files, err := os.ReadDir(frames)
			if err != nil || len(files) == 0 {
				return nil, errors.New("未找到续写视频帧")
			}
			args = append(args, "--init-img", join(frames, files[len(files)-1].Name()))
		} else {
			args = append(args, "--ref-video", frames)
		}
	}
	return args, nil
}

// Keep the original rectangle unmasked; sd-cli fills only the added margins.
func mediaOutpaint(data string, width, height int) (string, string, error) {
	raw, err := mediaBase64(data, mediaPictureMax)
	if err != nil {
		return "", "", err
	}
	img, err := decodeMediaImage(raw)
	if err != nil {
		return "", "", err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if width < w || height < h || width == w && height == h || width > 6272 || height > 6272 ||
		width*height > 40_000_000 {
		return "", "", errors.New("扩图需要更大的目标画布，宽高均不得小于原图")
	}
	bounds := image.Rect(0, 0, width, height)
	placed := image.Rect(0, 0, w, h).Add(image.Pt((width-w)/2, (height-h)/2))
	frame := image.NewRGBA(bounds)
	draw.Draw(frame, bounds, image.Black, image.Point{}, draw.Src)
	draw.Draw(frame, placed, img, img.Bounds().Min, draw.Src)
	mask := image.NewGray(bounds)
	draw.Draw(mask, bounds, image.White, image.Point{}, draw.Src)
	draw.Draw(mask, placed, image.Black, image.Point{}, draw.Src)
	png, err := encodeMediaPNG(frame)
	if err != nil {
		return "", "", err
	}
	maskPNG, err := encodeMediaPNG(mask)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(png), base64.StdEncoding.EncodeToString(maskPNG), nil
}
