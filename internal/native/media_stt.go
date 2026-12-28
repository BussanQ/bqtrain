package native

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

const audioRepo = "audio-cpp/audio.cpp-gguf"

var speechEngines = []string{"transformers", "gguf", "mtmd", "audiocpp"}
var qwenASR = []string{"Qwen3-ASR-0.6B", "Qwen3-ASR-1.7B"}

var audioASR = []string{
	"audiocpp-qwen3-asr-0.6b",
	"audiocpp-qwen3-asr-1.7b",
	"audiocpp-moonshine-tiny",
	"audiocpp-moonshine-small",
	"audiocpp-moonshine-medium",
	"audiocpp-parakeet-tdt-0.6b-v3",
	"audiocpp-canary-180m-flash",
	"audiocpp-nemotron-3.5-asr-0.6b",
}

func (s *Service) speechHost() *Service {
	if s.member != nil {
		return s.member.host
	}
	return s
}
func (s *Service) audioEngine(id, tool string) string {
	if rt, e := s.speechHost().engineStore().Runtime(id); e == nil {
		return rt.Executable
	}
	return mediaBinary(tool)
}
func (s *Service) mtmdCLI() string {
	s = s.speechHost()
	dir, _ := hostenv.LlamaDir(s.root, s.cfg)
	if dir != "" {
		if path, e := exec.LookPath(join(dir, "llama-mtmd-cli")); e == nil && filepath.IsAbs(path) {
			return path
		}
	}
	return mediaBinary("llama-mtmd-cli")
}

func (s *Service) audioCLI() string {
	return s.audioEngine(engines.Audio, "audiocpp_cli")
}
func (s *Service) sttBinary(engine string) string {
	switch engine {
	case "transformers":
		return s.TrainingPython()
	case "mtmd":
		return s.mtmdCLI()
	case "gguf":
		return s.audioEngine(engines.Whisper, "whisper-cli")
	case "audiocpp":
		return s.audioCLI()
	}
	return ""
}
func (s *Service) sttAllowed(model, engine string) bool {
	if s.member == nil {
		return true
	}
	repo, _, e := speechFiles(model, engine, "")
	if e != nil {
		return false
	}
	g, e := s.member.grant()
	return e == nil && g.allowsModel("", repo)
}
func (s *Service) asrPath(model, engine, variant string) (string, string) {
	if !s.sttAllowed(model, engine) {
		return "", ""
	}
	if engine == "gguf" {
		return s.whisperPath(model), ""
	}
	if engine == "transformers" && s.member == nil && filepath.IsAbs(model) {
		return model, ""
	}
	repo, names, e := speechFiles(model, engine, variant)
	if e != nil {
		return "", ""
	}
	switch engine {
	case "transformers":
		config := s.cachedMedia(repo, "config.json")
		if config == "" {
			return "", ""
		}
		folder := filepath.Dir(config)
		if pathExists(join(folder, "model.safetensors")) || pathExists(join(folder, "model.safetensors.index.json")) {
			return folder, ""
		}
	case "mtmd":
		if len(names) != 2 {
			return "", ""
		}
		file := s.cachedMedia(repo, names[0])
		if file == "" {
			return "", ""
		}
		mm := join(filepath.Dir(file), names[1])
		if pathExists(mm) {
			return file, mm
		}
	case "audiocpp":
		if len(names) == 1 {
			return s.cachedMedia(repo, names[0]), ""
		}
	}
	return "", ""
}
func pathExists(p string) bool {
	st, e := os.Stat(p)
	return e == nil && st.Mode().IsRegular() && st.Size() > 0
}

func speechVariants(engine, id string) []string {
	switch engine {
	case "audiocpp":
		if strings.Contains(id, "moonshine") {
			return []string{"Q8_0"}
		}
		if strings.Contains(id, "canary") {
			return []string{"Q8_0", "f32"}
		}
		return []string{"Q8_0", "f16"}
	case "mtmd":
		return []string{"Q8_0", "bf16"}
	}
	return nil
}
func (s *Service) mediaSTTStatus() M {
	status := M{
		"native":      true,
		"diarization": M{"available": s.audioCLI() != "", "downloaded": s.sortformer() != "", "model": "sortformer"},
	}
	selected := s.selectedMedia("stt")
	defaultDevice := s.get("bq_stt_device", "auto")
	for _, key := range speechEngines {
		choices := whisperNames
		def := "base"
		switch key {
		case "mtmd":
			choices = qwenASR
			def = choices[0]
		case "audiocpp":
			choices = audioASR
			def = choices[0]
		}
		items, downloaded := []string{}, []string{}
		variants, installed := map[string][]string{}, map[string][]string{}
		for _, id := range choices {
			if !s.sttAllowed(id, key) {
				continue
			}
			items = append(items, id)
			if ranges := speechVariants(key, id); len(ranges) > 0 {
				variants[id] = ranges
				for _, v := range ranges {
					if path, _ := s.asrPath(id, key, v); path != "" {
						installed[id] = append(installed[id], v)
					}
				}
			}
			if p, _ := s.asrPath(id, key, ""); p != "" {
				downloaded = append(downloaded, id)
			}
		}
		if !slices.Contains(items, def) {
			def = ""
			if len(items) > 0 {
				def = items[0]
			}
		}
		fields := M{
			"variants":            variants,
			"downloaded_variants": installed,
			"default_device":      defaultDevice,
			"models":              items,
			"available":           s.sttBinary(key) != "",
			"downloaded_models":   downloaded,
			"default_model":       def,
			"timestamps":          true,
			"translate":           key == "gguf" || key == "transformers",
			"custom_repo":         key == "transformers",
		}
		if selected.id != "" && selected.family == key && s.sttAllowed(selected.id, key) {
			fields["loaded_model"], fields["device"] = selected.id, selected.memory
			fields["gguf_variant"] = str(selected.tuning, "variant")
			fields["context_length"] = num(selected.tuning, "context")
			fields["load_id"] = selected.token
			status["active_engine"] = key
		}
		status[key] = fields
	}
	return status
}
func (s *Service) prepareSpeech(m M, model *mediaModel, probe bool) error {
	engine := str(m, "engine")
	if engine == "" {
		engine = "gguf"
	}
	if !slices.Contains(speechEngines, engine) || !s.sttAllowed(model.id, engine) {
		return noAccess
	}
	model.family = engine
	model.exe = s.sttBinary(engine)
	if model.exe == "" && !probe {
		return errors.New(
			map[string]string{"gguf": "未找到 whisper-cli，请配置 whisper.cpp。", "transformers": "请先配置含 PyTorch、Transformers 的独立计算环境。", "mtmd": "未找到 llama-mtmd-cli，请安装带音频支持的 llama.cpp。", "audiocpp": "请先安装 audio.cpp 或配置 audiocpp_cli。"}[engine],
		)
	}
	device := str(m, "device")
	if device == "" || device == "default" {
		device, _ = s.get("bq_stt_device", "auto").(string)
	}
	if device != "auto" && device != "cpu" && (device != "gpu" || engine != "transformers") {
		return errors.New("不支持所选的转写设备")
	}
	model.memory = device
	variant := str(m, "gguf_variant")
	if choices := speechVariants(engine, model.id); len(choices) > 0 && variant == "" &&
		!strings.Contains(model.id, ":") {
		variant = choices[0]
	}
	path, proj := s.asrPath(model.id, engine, variant)
	if path == "" {
		return errors.New("请先下载转写权重及配套文件")
	}
	model.path = path
	model.tuning = M{"variant": variant}
	switch engine {
	case "gguf":
		if device == "cpu" {
			model.args = []string{"-ng"}
		}
		return checkMediaWeight(path, true)
	case "mtmd":
		if checkMediaWeight(proj, false) != nil {
			return errors.New("缺少匹配的音频投影文件")
		}
		size := num(m, "context_length")
		if size != 0 && (size < 512 || size > 65536) {
			return errors.New("上下文长度为 512 到 65536，或设为 0 自动选择")
		}
		if size == 0 {
			size = 4096
		}
		model.tuning["projector"], model.tuning["context"] = proj, size
		return checkMediaWeight(path, false)
	case "audiocpp":
		if family := asrFamily(path); family != "" {
			model.tuning["family"] = family
		} else {
			return errors.New("未识别 audio.cpp 模型系列")
		}
		return checkMediaWeight(path, false)
	case "transformers":
		root, e := os.OpenRoot(path)
		if e != nil {
			return errors.New("无法打开模型目录")
		}
		defer root.Close()
		if e = checkWhisper(root, "config.json"); e != nil {
			return e
		}
		if !pathExists(join(path, "model.safetensors")) && !pathExists(join(path, "model.safetensors.index.json")) ||
			!pathExists(join(path, "preprocessor_config.json")) ||
			!pathExists(join(path, "tokenizer.json")) && !pathExists(join(path, "vocab.json")) {
			return errors.New("Whisper 目录缺少 SafeTensors 权重或处理器文件")
		}
		return nil
	}
	return noAccess
}

func asrFamily(path string) string {
	file := strings.ToLower(filepath.Base(path))
	for prefix, family := range map[string]string{"moonshine-": "moonshine_asr", "qwen3-asr-": "qwen3_asr", "parakeet-": "parakeet_tdt", "nemotron-": "nemotron_asr", "canary-": "canary_asr"} {
		if strings.HasPrefix(file, prefix) {
			return family
		}
	}
	return ""
}
func (s *Service) sttCapabilities(r *http.Request, m M) (M, error) {
	model := mediaModel{id: str(m, "model")}
	if model.id == "" {
		model.id = r.URL.Query().Get("model")
	}
	if str(m, "engine") == "" && r.Method == "GET" {
		m = M{"engine": r.URL.Query().Get("engine")}
	}
	if e := s.prepareSpeech(m, &model, true); e != nil {
		return M{"valid": false, "reason": fmt.Sprint(e)}, nil
	}
	return M{
		"valid":      true,
		"model":      model.id,
		"engine":     model.family,
		"available":  model.exe != "",
		"device":     model.memory,
		"timestamps": true,
		"translate":  model.family == "gguf" || model.family == "transformers",
	}, nil
}
