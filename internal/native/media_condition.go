package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"
)

func visualRange(m M, k string, low, high float64, integer bool) error {
	if m[k] == nil {
		return nil
	}
	v := mediaFloat(m, k, math.NaN())
	if math.IsNaN(v) || v < low || v > high || (integer && math.Trunc(v) != v) {
		return fmt.Errorf("参数 %s 应在 %g 到 %g 之间", k, low, high)
	}
	return nil
}

func videoConditioning(model mediaModel, m M) error {
	family := model.family
	start, end := str(m, "first_frame") != "", str(m, "last_frame") != ""
	clip := str(m, "continuation_video") != ""
	images, videos, audios := len(
		list(m["reference_images"]),
	), len(
		list(m["reference_videos"]),
	), len(
		list(m["reference_audios"]),
	)
	refs := images + videos + audios
	if !slices.Contains([]string{"", "first", "last"}, str(m, "continuation_keep")) {
		return errors.New("续写请选择开头或结尾")
	}
	if clip && (start || end || refs > 0) {
		return errors.New("续写视频不能与首尾帧或参考素材同时使用")
	}
	if !slices.Contains([]string{"", "match", "max"}, str(m, "reference_image_size")) {
		return errors.New("参考图尺寸模式无效")
	}
	if model.exe != "diffusers" {
		return nil
	}
	cosmos := strings.HasPrefix(family, "cosmos3-")
	wan := family == "wan2.2-i2v-a14b" || family == "wan2.2-ti2v-5b"
	h3 := family == "minimax-h3"
	if clip && !cosmos {
		return errors.New("视频续写需要 Cosmos 3 管线")
	}
	if end && !h3 && !wan {
		return errors.New("所选模型不支持尾帧")
	}
	if start && !h3 && !wan && !cosmos && !strings.HasPrefix(family, "ltx-") {
		return errors.New("所选模型不支持首帧")
	}
	if !start && (family == "wan2.2-i2v-a14b" || wan && end) {
		return errors.New("Wan 图生视频需要首帧")
	}
	if refs > 0 {
		if !h3 || model.h3Task != "ref2va" {
			return errors.New("参考图、视频或音频需要选择 MiniMax H3 的多素材参考分区")
		}
		if start || end || images > 9 || videos > 3 || audios > 3 || refs > 12 || images+videos == 0 {
			return errors.New("H3 参考模式最多九图、三段视频、三段音频，合计最多十二个，须含图或视频且不能同时指定关键帧")
		}
	} else if model.h3Task == "ref2va" {
		return errors.New("请提供参考图或视频，或改为首尾帧分区")
	}
	if h3 && num(m, "fps") != 0 && num(m, "fps") != 24 {
		return errors.New("MiniMax H3 生成帧率为 24 FPS")
	}
	if m["guidance_2"] != nil && !strings.HasSuffix(family, "-a14b") {
		return errors.New("第二阶段引导只适用于 Wan 2.2 A14B 双分支模型")
	}
	if m["audio_flow_shift"] != nil && !h3 {
		return errors.New("音频调度偏移只适用于 MiniMax H3")
	}
	if m["enable_sound"] == true && family != "cosmos3-nano" && !h3 && !strings.HasPrefix(family, "ltx-") {
		return errors.New("此模型不支持生成音轨")
	}
	return nil
}

func stageClip(dir, data string) (string, error) {
	b, err := mediaBase64(data, 96<<20)
	if err != nil {
		return "", err
	}
	ext := clipExtension(b)
	if ext == "" {
		return "", errors.New("请提供 MP4、MOV、WebM、MKV 或 AVI 格式的参考片段")
	}
	return mediaTemp(dir, randomID()+ext, bytes.NewReader(b), 96<<20)
}

func stageVideo(ctx context.Context, model mediaModel, dir string, m, cfg M) error {
	if err := videoConditioning(model, m); err != nil {
		return err
	}
	if num(cfg, "fps") == 0 {
		cfg["fps"] = 24
	}
	for _, k := range []string{"continuation_keep", "guidance_2", "flow_shift", "audio_flow_shift", "reference_image_size", "enable_sound"} {
		if m[k] != nil {
			cfg[k] = m[k]
		}
	}
	if data := str(m, "continuation_video"); data != "" {
		path, e := stageClip(dir, data)
		if e != nil {
			return e
		}
		cfg["continuation_video"] = path
	}
	sound := func(data string) (string, error) {
		b, err := mediaBase64(data, mediaSoundMax)
		if err != nil {
			return "", err
		}
		ext := ""
		switch {
		case bytes.HasPrefix(b, []byte("RIFF")) && len(b) > 12 && string(b[8:12]) == "WAVE":
			ext = ".wav"
		case bytes.HasPrefix(b, []byte("fLaC")):
			ext = ".flac"
		case bytes.HasPrefix(b, []byte("OggS")):
			ext = ".ogg"
		case bytes.HasPrefix(b, []byte("ID3")):
			ext = ".mp3"
		case clipExtension(b) != "":
			ext = clipExtension(b)
		default:
			wav, e := decodeMediaSound(ctx, b)
			if e != nil {
				return "", e
			}
			b = wav.bytes()
			ext = ".wav"
		}
		return mediaTemp(dir, randomID()+ext, bytes.NewReader(b), mediaSoundMax)
	}
	videos := []M{}
	audios := []string{}
	for _, item := range list(m["reference_videos"]) {
		raw := obj(item)
		start, end := mediaFloat(raw, "trim_start_seconds", 0), mediaFloat(raw, "trim_end_seconds", 0)
		if start < 0 || start > 86400 || end != 0 && (end <= start || end > 86400 || end-start > 15) {
			return errors.New("参考视频的截取时长应在十五秒内")
		}
		path, e := stageClip(dir, str(raw, "video"))
		if e != nil {
			return e
		}
		record := M{"video": path, "start": start, "end": end}
		if data := str(raw, "audio"); data != "" {
			name, e := sound(data)
			if e != nil {
				return e
			}
			record["audio"] = name
		}
		videos = append(videos, record)
	}
	for _, item := range list(m["reference_audios"]) {
		data, _ := item.(string)
		path, e := sound(data)
		if e != nil {
			return e
		}
		audios = append(audios, path)
	}
	cfg["reference_videos"], cfg["reference_audios"] = videos, audios
	return nil
}

func tunePipeline(f mediaFamily, m, cfg M, frame func(string) (string, error)) error {
	for _, k := range []string{"sampler", "schedule_type", "clip_skip", "cfg_rescale", "base_shift", "max_shift", "shift", "mask_blur", "inpaint_only_masked", "inpaint_padding", "layers", "cfg_interval_end", "live_preview", "workflow", "variation_seed", "variation_strength"} {
		if m[k] != nil {
			cfg[k] = m[k]
		}
	}
	if !slices.Contains(
		[]string{"", "default", "euler", "euler_a", "dpmpp_2m", "dpmpp_2m_sde", "unipc_2m"},
		str(m, "sampler"),
	) ||
		!slices.Contains([]string{"", "uniform", "karras", "exponential"}, str(m, "schedule_type")) {
		return errors.New("无效的采样参数")
	}
	if m["reference_resolution"] != nil {
		if f.name != "qwen-image-2.1" || !slices.Contains([]int{512, 1024, 2048}, num(m, "reference_resolution")) {
			return errors.New("Qwen Image 2.1 参考分辨率可选 512、1024 或 2048")
		}
		cfg["reference_resolution"] = num(m, "reference_resolution")
	}
	if f.name == "qwen-layered" {
		if !slices.Contains([]int{640, 1024}, max(num(cfg, "width"), num(cfg, "height"))) {
			return errors.New("分层长边请选择 640 或 1024")
		}
		if len(obj(m["hires"])) > 0 {
			return errors.New("请在分层后单独放大所需图层")
		}
	} else if m["layers"] != nil {
		return errors.New("图层参数需要 Qwen Image Layered")
	}
	if !slices.Contains([]string{"", "outpaint", "edit", "reference"}, str(m, "workflow")) {
		return errors.New("不支持的工作流")
	}
	if str(m, "workflow") == "reference" &&
		slices.Contains([]string{"sd15", "sdxl", "sd3", "flux", "z-image", "qwen-image"}, f.name) {
		return errors.New("此基座需要使用图生图或重绘，参考编辑请使用支持参考图的模型")
	}
	if m["shift"] != nil && (m["base_shift"] != nil || m["max_shift"] != nil) {
		return errors.New("固定偏移和动态偏移不能同时指定")
	}
	if c := obj(m["controlnet"]); len(c) > 0 {
		if !slices.Contains([]string{"sd15", "sdxl", "flux", "qwen-image"}, f.name) {
			return errors.New("该管线不支持 ControlNet")
		}
		path := str(c, "id")
		if !filepath.IsAbs(path) {
			return errors.New("请选择本机 ControlNet 权重或目录")
		}
		if nonemptyWeight(join(path, "config.json")) {
			files, _ := filepath.Glob(join(path, "*.safetensors"))
			if len(files) == 0 {
				return errors.New("ControlNet 目录缺少 SafeTensors 权重")
			}
			for _, file := range files {
				if e := checkMediaWeight(file, false); e != nil {
					return e
				}
			}
		} else if gguf(path) || checkMediaWeight(path, false) != nil {
			return errors.New("无效的 ControlNet 权重")
		}
		if e := visualRange(c, "strength", 0, 2, false); e != nil {
			return e
		}
		if !slices.Contains([]string{"", "passthrough", "canny"}, str(c, "control_type")) {
			return errors.New("控制图预处理无效")
		}
		input, e := frame(str(c, "image"))
		if e != nil {
			return e
		}
		cfg["controlnet"] = M{
			"file":   path,
			"image":  input,
			"kind":   str(c, "control_type"),
			"weight": mediaFloat(c, "strength", 1),
		}
	}
	return nil
}
