package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
)

func (s *Service) mediaAudio(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	if path == "preferences" || path == "dictation" {
		return s.dictation(r, path, m)
	}
	if r.Method == "GET" {
		switch path {
		case "catalog":
			return s.mediaCatalog(true), nil
		case "status":
			return s.mediaStatus("audio"), nil
		case "load-progress":
			return s.mediaProgress("audio"), nil
		case "stt/capabilities":
			return s.sttCapabilities(r, m)
		case "stt/status":
			return s.mediaSTTStatus(), nil
		case "system-voices":
			return systemVoices(r.Context())
		}
	}
	key, tail, _ := strings.Cut(path, "/")
	switch key {
	case "inputs", "voices", "transcripts":
		return s.mediaCollection(w, r, strings.TrimSuffix(key, "s"), tail, m)
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	switch path {
	case "analyze":
		wav, _, err := s.soundSource(m)
		if err != nil {
			return nil, err
		}
		return wav.levels(r.Context())
	case "download-plan":
		return s.mediaPlan(r, "audio", m)
	case "prepare":
		ctx, stop, e := s.mediaTask(r.Context(), "", "")
		if e != nil {
			return nil, e
		}
		defer stop()
		// Cache a narrator without disturbing the selected workspace model.
		return s.audioModel(r.WithContext(ctx), m, &mediaLoad{}, nil)
	case "load":
		return s.loadMedia(r, "audio", m)
	case "unload":
		token := str(m, "cancel_load_request_id")
		if token == "" {
			token = str(m, "load_id")
		}
		return s.unloadMedia("audio", token, str(m, "model_path"))
	case "stt/validate", "stt/capabilities":
		return s.sttCapabilities(r, m)
	case "stt/load":
		return s.loadMedia(r, "stt", m)
	case "stt/unload":
		return s.unloadMedia("stt", r.URL.Query().Get("load_id"), r.URL.Query().Get("model"))
	case "dictate":
		return s.dictateWithProvider(r, m)
	case "transcribe/raw", "transcribe/source":
		return s.transcribeMedia(w, r, path == "transcribe/raw", m)
	case "run", "speech":
		return s.runMediaAudio(w, r, m, path == "speech")
	case "cancel":
		s.media.mu.Lock()
		cancel := s.media.running["audio-"+str(m, "cancel_id")]
		s.media.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return M{"cancelled": cancel != nil}, nil
	}
	return nil, errMediaRoute
}

type audioTrack struct {
	role  string
	sound mediaWave
}

func systemVoices(ctx context.Context) ([]M, error) {
	rows := []M{}
	if mediaBinary("say") == "" {
		return rows, nil
	}
	raw, err := mediaExec(ctx, "", "say", nil, "-v", "?")
	if err != nil {
		return nil, err
	}
	for _, line := range strings.Split(string(raw), "\n") {
		head, _, _ := strings.Cut(line, "#")
		parts := strings.Fields(head)
		if len(parts) < 2 {
			continue
		}
		name := strings.Join(parts[:len(parts)-1], " ")
		rows = append(rows, M{"id": name, "name": name + " · " + parts[len(parts)-1]})
	}
	return rows, nil
}

func systemSay(ctx context.Context, m M) ([]audioTrack, error) {
	if mediaBinary("say") == "" {
		return nil, errors.New("本机没有系统语音，请选择语音提供商")
	}
	if m["workflow"] != "speak" || obj(m["inputs"])["reference"] != nil || obj(m["inputs"])["emotion"] != nil {
		return nil, errors.New("系统语音只支持文字朗读，使用参考音色请连接 audio.cpp")
	}
	dir, err := os.MkdirTemp("", "bq-say-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := join(dir, "speech.wav")
	args := []string{"-o", path, "--file-format=WAVE", "--data-format=LEI16@24000", "-f", "-"}
	if voice := str(m, "voice"); voice != "" {
		options, err := systemVoices(ctx)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(options, func(row M) bool { return str(row, "id") == voice }) {
			return nil, errors.New("所选系统音色不可用")
		}
		args = append(args, "-v", voice)
	}
	if m["speed"] != nil {
		args = append(args, "-r", strconv.Itoa(int(175*mediaFloat(m, "speed", 1))))
	}
	_, err = mediaExec(ctx, dir, "say", strings.NewReader(str(m, "text")), args...)
	if err != nil {
		return nil, err
	}
	data, err := readMediaOutput(path, mediaSoundMax)
	if err != nil {
		return nil, err
	}
	wav, err := readMediaWave(data)
	if err != nil {
		return nil, err
	}
	return []audioTrack{{"output", wav}}, nil
}

func (s *Service) runMediaAudio(w http.ResponseWriter, r *http.Request, m M, speech bool) (any, error) {
	if speech {
		m["workflow"], m["text"] = "speak", m["input"]
	}
	model, flow, provider := str(m, "model"), str(m, "workflow"), str(m, "provider_id")
	if speech && provider == "" {
		if model == "" {
			model = s.selectedMedia("audio").id
			if model == "" {
				model = systemSpeech
			}
			m["model"] = model
		}
		if voice := str(m, "voice"); voice != "" && mediaID.MatchString(voice) && model != systemSpeech {
			if record, e := s.mediaRecord("voice", voice); e == nil {
				if !audioSpec(model).supports("clone") {
					return nil, errors.New("已保存的音色需要支持克隆的语音模型")
				}
				m["inputs"] = M{"reference": M{"voice_id": voice}, "reference_text": record["transcript"]}
				delete(m, "voice")
				flow = "clone"
				m["workflow"] = flow
			}
		}
	}
	if !slices.Contains([]string{"speak", "clone", "convert", "edit", "music", "separate"}, flow) {
		return nil, errors.New("无效的音频任务")
	}
	if model == "" && provider == "" && flow == "speak" {
		model = systemSpeech
		m["model"] = model
	}
	if strings.TrimSpace(model) == "" {
		return nil, errors.New("请选择音频模型")
	}
	if len(str(m, "text")) > 65536 ||
		flow != "separate" && flow != "convert" && flow != "edit" && strings.TrimSpace(str(m, "text")) == "" {
		return nil, errors.New("请输入长度合适的文本")
	}
	if v := mediaFloat(m, "speed", 1); v < 0.25 || v > 4 {
		return nil, errors.New("语速需在 0.25 至 4 倍之间")
	}
	id := str(m, "cancel_id")
	if id == "" {
		id = randomID()
	}
	ctx, done, err := s.mediaTask(r.Context(), "audio-"+id, provider)
	if err != nil {
		return nil, err
	}
	defer done()
	var tracks []audioTrack
	if provider == "" {
		if model == systemSpeech {
			if flow != "speak" {
				return nil, errors.New("系统语音仅支持朗读")
			}
			tracks, err = systemSay(ctx, m)
		} else {
			tracks, err = s.localAudio(ctx, m, speech)
		}
	} else {
		c, e := s.mediaProvider(provider, model)
		if e != nil {
			return nil, e
		}
		if m["version"] != nil && str(m, "version") != str(c.config, "updated_at") {
			return nil, errors.New("语音连接已变更，请重新确认")
		}
		if flow == "speak" && m["audio_cpp"] != true && len(obj(m["inputs"])) == 0 {
			voice := str(m, "voice")
			if voice == "" {
				voice = "alloy"
			}
			payload := M{"model": model, "input": str(m, "text"), "voice": voice, "response_format": "wav"}
			for _, key := range []string{"instructions", "speed"} {
				if m[key] != nil {
					payload[key] = m[key]
				}
			}
			tracks, err = c.requestTracks(ctx, "/audio/speech", payload)
		} else {
			if !c.mediaLoopback() {
				return nil, errors.New("此任务需要通过 127.0.0.1 或 [::1] 连接本机 audio.cpp 服务")
			}
			tracks, err = s.audioCpp(ctx, m, func(_ string, body M, path string) ([]audioTrack, error) {
				if flow == "convert" || flow == "music" {
					delete(body, "model")
					body = M{"model": model, "request": body}
				}
				return c.requestTracks(ctx, path, body)
			})
		}
	}
	if err != nil {
		return nil, err
	}
	if len(tracks) == 0 {
		return nil, errors.New("未收到音轨")
	}
	if speech {
		return serveMedia(w, r, "speech.wav", "audio/wav", bytes.NewReader(tracks[0].sound.bytes()))
	}
	return s.saveAudioTracks(ctx, m, tracks)
}

func (c *connection) requestTracks(ctx context.Context, path string, body M) ([]audioTrack, error) {
	res, err := c.mediaDo(ctx, path, "application/json", strings.NewReader(encode(body)))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	raw, err := mediaRead(res.Body, mediaSoundMax)
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		var objReply M
		if json.Unmarshal(raw, &objReply) != nil || objReply == nil || objReply["error"] != nil {
			return nil, badReply
		}
		items := list(objReply["named_audio_outputs"])
		if len(items) == 0 {
			items = []any{objReply}
		}
		if len(items) > 16 {
			return nil, badReply
		}
		out := []audioTrack{}
		for _, v := range items {
			item := obj(v)
			role := str(item, "id")
			if role == "" || !mediaID.MatchString(role) || c.key != "" && strings.Contains(role, c.key) {
				role = "output"
			}
			b, err := mediaBase64(str(item, "audio"), mediaSoundMax)
			if err != nil {
				return nil, badReply
			}
			wav, err := readMediaWave(b)
			if err != nil {
				return nil, err
			}
			out = append(out, audioTrack{role, wav})
		}
		return out, nil
	}
	wav, err := decodeMediaSound(ctx, raw)
	if err != nil {
		return nil, err
	}
	return []audioTrack{{"output", wav}}, nil
}

// audio.cpp task requests accept paths on the host. Build them from checked
// source IDs in a private working directory, never from arbitrary paths or URLs.
func (s *Service) audioCpp(
	ctx context.Context,
	m M,
	run func(string, M, string) ([]audioTrack, error),
) ([]audioTrack, error) {
	dir, err := os.MkdirTemp("", "bq-audio-task-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	opt := M{}
	for key, value := range obj(m["options"]) {
		if !mediaID.MatchString(key) {
			return nil, errors.New("无效的模型参数名称")
		}
		low := strings.ToLower(key)
		for _, sensitive := range []string{"path", "file", "ref", "url", "dir", "audio", "command", "output"} {
			if strings.Contains(low, sensitive) {
				return nil, errors.New("音频参数不能指定文件或程序")
			}
		}
		switch v := value.(type) {
		case string:
			if len(v) > 4000 || strings.ContainsAny(v, "/\\\x00") {
				return nil, errors.New("无效的音频模型参数")
			}
		case float64, int, bool:
		default:
			return nil, errors.New("模型参数仅接受数字、文本或布尔值")
		}
		opt[key] = fmt.Sprint(value)
	}
	inputs := obj(m["inputs"])
	paths := map[string]string{}
	probe := map[string]float64{}
	for _, key := range []string{"source", "target", "reference", "emotion"} {
		if inputs[key] == nil {
			continue
		}
		wav, _, err := s.soundSource(obj(inputs[key]))
		if err != nil {
			return nil, err
		}
		if key != "source" && wav.duration() > 30 {
			return nil, errors.New("参考音频最长 30 秒")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if key == "source" && str(m, "provider_id") == "" && m["workflow"] == "separate" {
			tracks := map[string]int{"htdemucs": 4, "htdemucs_6stems": 6, "mel_band_roformer": 2, "bs_roformer": 2}[audioSpec(str(m, "model")).family]
			wav, err = wav.convertPCM(ctx, 44100, 2, mediaSoundMax/max(2, tracks)-1024)
			if err != nil {
				return nil, err
			}
		}
		probe[key] = wav.duration()
		paths[key], err = mediaTemp(dir, key+".wav", bytes.NewReader(wav.bytes()), mediaSoundMax)
		if err != nil {
			return nil, err
		}
	}
	model, flow, text := str(m, "model"), str(m, "workflow"), str(m, "text")
	source := paths["source"]
	if source == "" && (flow == "convert" || flow == "separate" || flow == "edit" || m["mode"] == "edit") {
		return nil, errors.New("请选择音频来源")
	}
	body := M{"model": model}
	path := "/tasks/run"
	repeat := 1
	var edits []string
	switch flow {
	case "clone", "speak":
		if flow == "clone" && paths["reference"] == "" {
			return nil, errors.New("请先选择参考音色")
		}
		if paths["emotion"] != "" {
			body["text"], body["audio"] = text, paths["emotion"]
		} else {
			body["input"] = text
			path = "/audio/speech"
		}
		if paths["reference"] != "" {
			body["voice_ref"] = paths["reference"]
		}
		if t := str(inputs, "reference_text"); t != "" {
			body["reference_text"] = t
		}
		for _, k := range []string{"speed", "instructions", "language", "voice"} {
			if m[k] != nil {
				body[k] = m[k]
			}
		}
	case "separate":
		body["audio"] = source
	case "edit":
		if probe["source"] > 30 {
			return nil, errors.New("编辑的源音频最长 30 秒")
		}
		edit := obj(m["edit"])
		switch {
		case edit["mode"] == "delivery":
			opt["template_name"] = "acoustic_edit"
			speed, pitch := mediaFloat(edit, "speed", 1), num(edit, "pitch_steps")
			if speed < 0.5 || speed > 2 || pitch < -12 || pitch > 12 {
				return nil, errors.New("语速或音高超出编辑范围")
			}
			if speed != 1 {
				edits = append(edits, fmt.Sprintf("adjust the speed to %gx", speed))
			}
			if pitch != 0 {
				edits = append(edits, fmt.Sprintf("shift the pitch by %d steps", pitch))
			}
			if len(edits) == 0 {
				return nil, errors.New("请先设置语速或音高")
			}
		case str(edit, "markup") != "":
			if len(str(edit, "markup")) > 16384 {
				return nil, errors.New("编辑标记过长")
			}
			opt["template_name"] = "edit"
			body["text"], body["source_audio"] = str(edit, "markup"), source
		case len(list(edit["instructions"])) > 0:
			opt["template_name"] = "semantic_edit"
			for _, line := range list(edit["instructions"]) {
				v, ok := line.(string)
				if !ok || strings.TrimSpace(v) == "" || len(v) > 4000 || len(edits) >= 8 {
					return nil, errors.New("编辑指令每行一条，最多八条")
				}
				edits = append(edits, strings.TrimSpace(v))
			}
		default:
			if strings.TrimSpace(text) == "" {
				return nil, errors.New("请填写编辑后的文本")
			}
			body["source_audio"], body["target_text"] = source, text
			if strings.Contains(strings.ToLower(model), "vevo") {
				body["route"] = "editing"
			}
			if original := str(inputs, "reference_text"); original != "" {
				body["reference_text"] = original
			}
		}
	case "convert":
		if probe["source"] > 300 {
			return nil, errors.New("音色转换单次最多处理 5 分钟")
		}
		conv := obj(m["convert"])
		target := paths["target"]
		vevo := strings.Contains(strings.ToLower(model), "vevo") || conv["style"] == "target"
		if vevo {
			if target == "" {
				return nil, errors.New("该模型需要参考音色")
			}
			body["source_audio"], body["target_voice"] = source, target
		} else {
			body["audio"] = source
			if target != "" {
				body["voice_ref"] = target
			} else {
				voice := str(conv, "voice")
				if !mediaID.MatchString(voice) {
					return nil, errors.New("请选择转换目标")
				}
				opt["voice_id"] = voice
			}
		}
		pitch := num(conv, "pitch")
		if pitch < -24 || pitch > 24 {
			return nil, errors.New("音高超出范围")
		}
		switch {
		case conv["style"] == "target":
			if str(inputs, "source_text") == "" || conv["mode"] == "singing" {
				return nil, errors.New("目标风格需要说话模式、源音频文本和参考音色")
			}
			body["route"], body["style_ref"], body["target_text"] = "style_converted_vc", target, str(
				inputs,
				"source_text",
			)
		case vevo:
			if conv["pitch_auto"] != true {
				opt["use_pitch_shift"] = strconv.FormatBool(pitch != 0)
				if pitch != 0 {
					opt["source_shift_steps"] = strconv.Itoa(pitch)
				}
			}
		case conv["pitch_auto"] == true:
			opt["auto_f0_adjust"] = "true"
		default:
			if pitch != 0 {
				opt["semitone_shift"] = strconv.Itoa(pitch)
			}
		}
	case "music":
		repeat = max(1, num(m, "variations"))
		if repeat > 4 {
			return nil, errors.New("一次最多生成四个变体")
		}
		body["text"] = text
		if m["mode"] == "edit" {
			edit := obj(m["edit"])
			body["audio"] = source
			strength := mediaFloat(edit, "strength", 0.65)
			duration := probe["source"]
			if strength < 0 || strength > 1 {
				return nil, errors.New("音频编辑强度超出范围")
			}
			if edit["action"] == "extend" || edit["action"] == "continue" {
				if d := mediaFloat(edit, "extend_s", 10); d <= 0 || d > 600 {
					return nil, errors.New("续写时长超出范围")
				}
			}
			switch action := str(edit, "action"); action {
			case "repaint", "extend", "inpaint":
				start, end := duration, duration+mediaFloat(edit, "extend_s", 10)
				if action != "extend" {
					items := list(edit["ranges"])
					if len(items) != 1 {
						return nil, errors.New("请选择编辑时间段")
					}
					start, end = mediaFloat(obj(items[0]), "start_s", -1), mediaFloat(obj(items[0]), "end_s", -1)
				}
				if start < 0 || end <= start || start > duration || action != "extend" && end > duration ||
					end > duration+600 {
					return nil, errors.New("音频编辑时间段无效")
				}
				if action == "inpaint" {
					opt["audio_input_kind"], opt["inpaint_mask_start_seconds"], opt["inpaint_mask_end_seconds"] = "inpaint_audio", start, end
				} else {
					opt["route"], opt["repainting_start"], opt["repainting_end"] = "repaint", start, end
					if action == "repaint" {
						opt["repaint_strength"] = strength
					}
				}
			case "cover":
				opt["route"], opt["audio_cover_strength"] = "cover", 1-strength
			case "continue":
				opt["route"], opt["duration_seconds"] = "complete", duration+mediaFloat(edit, "extend_s", 10)
			case "restyle":
				opt["audio_input_kind"], opt["init_noise_level"] = "init_audio", strength
			default:
				return nil, errors.New("无效的音频编辑操作")
			}
		} else {
			d := mediaFloat(m, "duration_s", 30)
			if d < 0.5 || d > 600 {
				return nil, errors.New("音频时长须为 0.5 到 600 秒")
			}
			body["duration_seconds"] = d
			if m["instrumental"] == true {
				body["lyrics"] = "[Instrumental]"
			} else if str(m, "lyrics") != "" {
				body["lyrics"] = str(m, "lyrics")
			}
		}
	}
	if m["max_tokens"] != nil {
		if v := num(m, "max_tokens"); v < 1 || v > 1<<20 {
			return nil, errors.New("Token 数量超出范围")
		}
		opt["max_tokens"] = strconv.Itoa(num(m, "max_tokens"))
	}
	if len(opt) > 0 {
		for key, v := range opt {
			opt[key] = fmt.Sprint(v)
		}
		body["options"] = opt
	}
	// An instruction edit consumes the preceding step's WAV. Publish only
	// the final recording and remove intermediate files with the task.
	if len(edits) > 0 {
		if m["seed"] != nil {
			body["seed"] = strconv.Itoa(num(m, "seed"))
		}
		for i, line := range edits {
			body["audio"], opt["instruction"] = source, line
			tracks, err := run(dir, body, path)
			if err != nil {
				return nil, err
			}
			if len(tracks) != 1 {
				return nil, errors.New("语音编辑应只返回一条音轨")
			}
			if i+1 == len(edits) {
				return tracks, nil
			}
			source, err = mediaTemp(
				dir,
				fmt.Sprintf("step-%d.wav", i),
				bytes.NewReader(tracks[0].sound.bytes()),
				mediaSoundMax,
			)
			if err != nil {
				return nil, err
			}
		}
	}
	out := []audioTrack{}
	for i := 0; i < repeat; i++ {
		req := maps.Clone(body)
		if m["seed"] != nil {
			req["seed"] = strconv.Itoa(num(m, "seed") + i)
		}
		tracks, err := run(dir, req, path)
		if err != nil {
			return nil, err
		}
		if repeat > 1 {
			for j := range tracks {
				tracks[j].role = fmt.Sprintf("变体 %d", i+1)
			}
		}
		out = append(out, tracks...)
	}
	return out, nil
}
