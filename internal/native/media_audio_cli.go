package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"bqtrain/internal/engines"
)

func (s *Service) localAudio(ctx context.Context, m M, speech bool) ([]audioTrack, error) {
	id, flow := str(m, "model"), str(m, "workflow")
	spec := audioSpec(id)
	if !spec.supports(flow) {
		return nil, errors.New("所选本机模型不支持此音频任务")
	}
	if !s.allowAudioPackage() {
		return nil, noAccess
	}
	model := s.selectedMedia("audio")
	// Playback may borrow another already-downloaded voice. Never replace the
	// active audio workspace model or fetch weights from a playback request.
	variant := str(m, "gguf_variant")
	if speech && (model.id != id || variant != "" && !strings.EqualFold(variant, str(model.tuning, "variant"))) {
		file := spec.filename(variant)
		path := s.cachedMedia(audioRepo, file)
		if !spec.ready(path) {
			return nil, errors.New("朗读模型未下载，请先准备音频权重")
		}
		model = mediaModel{
			id:     id,
			path:   path,
			family: spec.family,
			memory: "auto",
			exe:    engines.Audio,
			tuning: M{"variant": variant},
		}
	}
	if model.id != id || model.exe != engines.Audio || m["load_id"] != nil && str(m, "load_id") != model.token {
		return nil, errors.New("请先在音频工作区选用对应的语音模型")
	}
	if err := validateAudioOptions(obj(m["options"])); err != nil {
		return nil, err
	}
	if err := visualRange(m, "seed", -1, 1<<32-4, true); err != nil {
		return nil, err
	}
	if err := visualRange(m, "max_tokens", 1, 32768, true); err != nil {
		return nil, err
	}
	if err := visualRange(m, "speed", .25, 4, false); err != nil {
		return nil, err
	}
	if inputs := obj(m["inputs"]); inputs["emotion"] != nil {
		return nil, errors.New("所选模型不支持独立的情感参考音频")
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	release, err := s.compute.reserve(ctx, "audio", model.memory != "cpu", true, stop)
	if err != nil {
		return nil, err
	}
	defer release()
	unlock, err := s.speechHost().managed.lease(engines.Audio)
	if err != nil {
		return nil, err
	}
	defer unlock()
	exe := s.audioCLI()
	if exe == "" {
		return nil, errors.New("请先安装 audio.cpp")
	}
	if model.token != "" && s.selectedMedia("audio").token != model.token || checkMediaWeight(model.path, false) != nil {
		return nil, errors.New("音频模型已变更，请重新选用")
	}
	if s.member != nil &&
		(!s.allowAudioPackage() || !s.memberPath(model.path) || model.path != s.cachedMedia(audioRepo, spec.filename(str(model.tuning, "variant")))) {
		return nil, noAccess
	}
	return s.audioCpp(ctx, m, func(dir string, body M, _ string) ([]audioTrack, error) {
		return model.runAudioCLI(ctx, dir, exe, spec, m, body)
	})
}

// Never forward arbitrary request-option keys, session overrides or file names.
// Paths in body have already been staged from workspace media IDs.
func validateAudioOptions(opt M) error {
	bounds := map[string][3]float64{
		"temperature": {0, 5, 0}, "top_p": {0, 1, 0}, "top_k": {0, 65536, 1}, "repetition_penalty": {0, 10, 0},
		"guidance_scale": {
			0,
			50,
			0,
		}, "num_inference_steps": {1, 500, 1}, "max_steps": {1, 32768, 1}, "text_chunk_size": {8, 4096, 1},
		"speaker_scale": {0, 10, 0}, "energy_scale": {0, 4, 0}, "pitch_shift": {-24, 24, 0}, "num_beams": {1, 16, 1},
		"bpm": {
			20,
			400,
			1,
		}, "speed": {.25, 4, 0}, "sigma": {0, 10, 0}, "cfg_scale": {0, 50, 0}, "length_scale": {.1, 4, 0},
	}
	for k, v := range opt {
		if v == nil {
			return errors.New("音频参数不能为空")
		}
		if r, ok := bounds[k]; ok {
			if e := visualRange(opt, k, r[0], r[1], r[2] != 0); e != nil {
				return e
			}
			continue
		}
		switch k {
		case "do_sample", "use_xvector", "f0_condition":
			if _, ok := v.(bool); !ok {
				return fmt.Errorf("%s 应使用布尔值", k)
			}
		case "sampler_mode":
			if !slices.Contains([]string{"euler", "midpoint", "rk4"}, str(opt, k)) {
				return errors.New("无效的语音采样方法")
			}
		case "text_chunk_mode":
			if !slices.Contains([]string{"default", "tag_aware", "japanese", "endline"}, str(opt, k)) {
				return errors.New("无效的分段方式")
			}
		default:
			return fmt.Errorf("本机音频不支持参数 %s", k)
		}
	}
	return nil
}

func (model mediaModel) runAudioCLI(
	ctx context.Context,
	dir, exe string,
	spec audioPackage,
	m, body M,
) ([]audioTrack, error) {
	args, err := model.localAudioArgs(spec, m, body)
	if err != nil {
		return nil, err
	}
	separate := m["workflow"] == "separate"
	out, err := os.MkdirTemp(dir, "render-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(out)
	if separate {
		args = append(args, "--out-dir", out)
	} else {
		args = append(args, "--out", join(out, "output.wav"))
	}
	if e := runMediaExecutable(ctx, dir, "audio.cpp", exe, nil, io.Discard, args...); e != nil {
		return nil, e
	}
	items, e := os.ReadDir(out)
	if e != nil || len(items) > 16 {
		return nil, errors.New("音频引擎返回的文件数量异常")
	}
	tracks := []audioTrack{}
	budget := int64(mediaSoundMax)
	for _, item := range items {
		if filepath.Ext(item.Name()) != ".wav" || !item.Type().IsRegular() {
			continue
		}
		role := strings.TrimSuffix(item.Name(), ".wav")
		if !mediaID.MatchString(role) || !separate && role != "output" {
			return nil, errors.New("无效的输出音轨名")
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		b, err := readMediaOutput(join(out, item.Name()), budget)
		if err != nil {
			return nil, err
		}
		budget -= int64(len(b))
		wave, err := readMediaWave(b)
		if err != nil {
			return nil, err
		}
		tracks = append(tracks, audioTrack{role, wave})
	}
	if len(tracks) == 0 || separate && len(tracks) < 2 {
		return nil, errors.New("未收到完整的 WAV 音轨")
	}
	return tracks, nil
}

func (model mediaModel) localAudioArgs(spec audioPackage, m, body M) ([]string, error) {
	flow := str(m, "workflow")
	task := map[string]string{"speak": "tts", "clone": "clon", "convert": "vc", "edit": "tts", "music": "gen", "separate": "sep"}[flow]
	fields := maps.Clone(body)
	opt := maps.Clone(obj(fields["options"]))
	if opt == nil {
		opt = M{}
	}
	if text := str(fields, "input"); text != "" {
		fields["text"] = text
	}
	switch flow {
	case "speak", "clone":
		text := str(fields, "text")
		lang := strings.ToLower(str(fields, "language"))
		if lang == "auto" {
			lang = ""
		}
		if spec.family == "kokoro_tts" {
			if lang == "zh-cn" || lang == "zh-tw" {
				lang = "zh"
			}
			if lang == "en" {
				lang = "en-us"
			}
			if fields["voice"] == nil || fields["voice"] == "" {
				if lang == "" && strings.ContainsFunc(text, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
					lang = "zh"
				}
				fields["voice"] = map[string]string{"zh": "zf_xiaobei", "ja": "jf_alpha", "en-gb": "bf_alice", "fr": "ff_siwis", "es": "ef_dora", "it": "if_sara", "hi": "hf_alpha", "pt-br": "pf_dora"}[lang]
			}
		}
		if lang != "" && !mediaID.MatchString(lang) {
			return nil, errors.New("无效的语音语言代码")
		}
		fields["language"] = lang
		if spec.family == "firered_audio" {
			if flow == "speak" {
				task = "vdes"
				if str(fields, "instructions") == "" {
					return nil, errors.New("FireRedAudio 需要声音描述")
				}
				opt["instruct"] = fields["instructions"]
				delete(fields, "instructions")
				opt["template_name"] = "voice_design"
			} else {
				if str(fields, "reference_text") == "" {
					return nil, errors.New("请填写参考声音对应的文字")
				}
				opt["template_name"] = "tts_clone"
			}
		}
		if spec.family == "qwen3_tts" {
			switch {
			case strings.HasSuffix(spec.name, "-voicedesign"):
				task = "vdes"
				if str(fields, "instructions") == "" {
					return nil, errors.New("VoiceDesign 需要声音描述")
				}
			case strings.HasSuffix(spec.name, "-customvoice"):
				if str(fields, "voice") == "" {
					fields["voice"] = "Vivian"
				}
			default:
				task = "tts"
				if str(fields, "reference_text") == "" {
					return nil, errors.New("请填写参考声音对应的文字")
				}
			}
		}
		if spec.family == "voxcpm2" && str(fields, "instructions") != "" {
			fields["text"] = "(" + str(fields, "instructions") + ")" + text
			delete(fields, "instructions")
		}
		if spec.family == "pocket_tts" && flow == "speak" && str(fields, "voice") == "" {
			fields["voice"] = "alba"
		}
		if spec.family == "supertonic" && str(fields, "voice") == "" {
			fields["voice"] = "F1"
		}
		if voice := str(fields, "voice"); voice != "" &&
			(!slices.Contains(strings.Fields(spec.speakers), voice) && !validBlend(voice, spec)) {
			return nil, errors.New("请从模型提供的内置音色中选择")
		}
		if mediaFloat(fields, "speed", 1) == 1 {
			delete(fields, "speed")
		}
	case "convert":
		singing := obj(m["convert"])["mode"] == "singing"
		if singing {
			task = "svc"
		}
		if str(fields, "voice_ref") == "" && str(fields, "target_voice") == "" {
			return nil, errors.New("请选择目标声音参考音频")
		}
		switch spec.family {
		case "vevo2":
			if str(fields, "route") == "" {
				fields["route"] = "style_preserved_" + task
			}
		case "seed_vc":
			if str(fields, "target_voice") != "" {
				return nil, errors.New("切换到 Vevo2 可使用目标风格")
			}
			fields["route"] = "v2_vc"
			if singing {
				fields["route"] = "v1_svc"
			} else if opt["semitone_shift"] != nil || opt["auto_f0_adjust"] != nil {
				fields["route"] = "v1_whisper_bigvgan_vc"
			}
		case "chatterbox":
			if singing || str(fields, "target_voice") != "" || opt["semitone_shift"] != nil ||
				opt["auto_f0_adjust"] != nil {
				return nil, errors.New("Chatterbox 仅支持保留原语调的语音转换")
			}
		}
	case "edit":
		if spec.family == "firered_audio" {
			task = "gen"
			if str(opt, "instruction") == "" || str(fields, "audio") == "" {
				return nil, errors.New("请选择表达调整或填写 FireRedAudio 编辑指令")
			}
			opt["instruct"] = opt["instruction"]
			delete(opt, "instruction")
		} else if spec.family == "vevo2" {
			task = "s2s"
			if str(fields, "target_text") == "" {
				return nil, errors.New("Vevo2 编辑需要替换后的整句文字")
			}
			delete(fields, "reference_text")
		} else {
			if source := str(fields, "source_audio"); source != "" {
				opt["source_audio"] = source
				delete(fields, "source_audio")
			}
			if str(opt, "template_name") != "edit" || str(fields, "text") == "" {
				return nil, errors.New("DotTTS Edit 需要带有编辑标签的文本")
			}
		}
	case "music":
		if spec.family == "ace_step" {
			if opt["audio_input_kind"] != nil {
				return nil, errors.New("重绘片段和续写请使用 ACE-Step 对应的操作")
			}
			fields["route"] = "text2music"
			for k, v := range map[string]string{"route": "route", "duration_seconds": "duration_seconds", "repainting_start": "repaint_start", "repainting_end": "repaint_end", "repaint_strength": "repaint_strength"} {
				if opt[k] != nil {
					fields[v] = opt[k]
					delete(opt, k)
				}
			}
		} else {
			if opt["route"] != nil {
				return nil, errors.New("Stable Audio 编辑仅支持局部替换和风格调整")
			}
			if str(fields, "lyrics") != "" && str(fields, "lyrics") != "[Instrumental]" {
				return nil, errors.New("此模型不支持歌词")
			}
			delete(fields, "lyrics")
			for _, k := range []string{"inpaint_mask_start_sec", "inpaint_mask_end_sec"} {
				if v := opt[k+"onds"]; v != nil {
					opt[k] = v
					delete(opt, k+"onds")
				}
			}
		}
	}
	backend := "best"
	if model.memory == "cpu" {
		backend = "cpu"
	}
	args := []string{
		"--task",
		task,
		"--family",
		spec.family,
		"--mode",
		"offline",
		"--backend",
		backend,
		"--model",
		model.path,
		"--out-format",
		"pcm16",
	}
	for _, key := range []string{"route", "audio", "source_audio", "voice_ref", "target_voice", "style_ref", "target_text", "text", "lyrics", "reference_text", "language", "voice", "instructions", "speed", "duration_seconds", "seed", "repaint_start", "repaint_end", "repaint_strength"} {
		if fields[key] == nil {
			continue
		}
		value := fmt.Sprint(fields[key])
		if value == "" {
			continue
		}
		if strings.ContainsRune(value, 0) || strings.HasPrefix(strings.TrimSpace(value), "--") || len(value) > 65536 {
			return nil, fmt.Errorf("音频参数 %s 无效", key)
		}
		name := strings.ReplaceAll(key, "_", "-")
		switch key {
		case "voice":
			name = "voice-id"
		case "speed":
			name = "speaking-rate"
		case "route":
			name = "task-route"
		case "instructions":
			name = "instruct"
		}
		args = append(args, "--"+name, value)
	}
	for _, k := range slices.Sorted(maps.Keys(opt)) {
		if slices.Contains(
			[]string{
				"temperature",
				"top_k",
				"top_p",
				"repetition_penalty",
				"max_tokens",
				"max_steps",
				"num_inference_steps",
				"guidance_scale",
				"do_sample",
				"num_beams",
				"text_chunk_mode",
				"text_chunk_size",
				"pitch_shift",
				"energy_scale",
				"use_pitch_shift",
				"source_shift_steps",
			},
			k,
		) {
			args = append(args, "--"+strings.ReplaceAll(k, "_", "-"), fmt.Sprint(opt[k]))
		} else {
			args = append(args, "--request-option", k+"="+fmt.Sprint(opt[k]))
		}
	}
	return args, nil
}

func validBlend(value string, spec audioPackage) bool {
	if spec.family != "kokoro_tts" || len(value) > 1024 {
		return false
	}
	parts := strings.Split(value, "+")
	if len(parts) > 16 {
		return false
	}
	total := 0.0
	for _, part := range parts {
		name, tail, ok := strings.Cut(part, "(")
		if !slices.Contains(strings.Fields(spec.speakers), name) {
			return false
		}
		w := 1.0
		if ok {
			number, closed := strings.CutSuffix(tail, ")")
			if !closed {
				return false
			}
			scale, err := strconv.ParseFloat(number, 64)
			if err != nil || !(scale >= 0 && scale <= 1000) {
				return false
			}
			w = scale
		}
		total += w
	}
	return total > 0
}
