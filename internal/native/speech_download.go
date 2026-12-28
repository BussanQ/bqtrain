package native

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
)

// Dictation has a separate start/cancel API. Only its file transfer belongs
// here. The media module handles local transcription and engine detection.
const sttRoute = "inference/audio/stt/download"

func (s *Service) speechTransfer(r *http.Request, p string, m M) (M, error) {
	if p != sttRoute {
		id := r.URL.Query().Get("download_id")
		if p == sttRoute+"/cancel" && r.Method == "POST" {
			id = str(m, "download_id")
		} else if p != sttRoute+"-status" || r.Method != "GET" {
			return nil, errors.New("无效的转写下载请求")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, d := range s.jobs {
			if d.owner != "stt" || id != fmt.Sprint(d.generation) {
				continue
			}
			if p == sttRoute+"/cancel" && d.working() {
				d.state = "cancelling"
				d.cancel()
			}
			return d.speechStatus(), nil
		}
		return nil, errors.New("转写下载任务已变更，请查看下载记录")
	}
	if r.Method != "POST" {
		return nil, errors.New("请使用 POST 启动下载")
	}
	model, engine := str(m, "model"), str(m, "engine")
	repo, files, err := speechFiles(model, engine, str(m, "gguf_variant"))
	if err != nil {
		return nil, err
	}
	o, err := s.modelOrigin(r, repo, str(m, "hub_source"))
	if err != nil {
		return nil, err
	}
	if m["preview"] == true {
		x, err := o.manifest(r.Context())
		if err != nil {
			return nil, err
		}
		if len(files) == 0 {
			files, err = x.whisperFiles()
			if err != nil {
				return nil, err
			}
		}
		plan, err := o.plan(x, "@stt", "", files)
		if err != nil {
			return nil, err
		}
		return M{
			"revision":    x.SHA,
			"hub_source":  o.source,
			"total_bytes": planSize(plan),
			"repo_id":     repo,
			"files":       files,
		}, nil
	}
	rev := str(m, "revision")
	if m["revision"] != nil && (!revision.MatchString(rev) || str(m, "hub_source") != o.source) {
		return nil, errors.New("转写下载清单已变更")
	}
	scope := fmt.Sprintf("@stt-%x", sha256.Sum256([]byte(engine+":"+model+":"+str(m, "gguf_variant"))))
	d, _, err := s.startDownload(o, repo, scope, "", "", "stt", "", rev, files)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return d.speechStatus(), nil
}

func (d *download) speechStatus() M {
	return M{
		"native_models": true,
		"download_id":   fmt.Sprint(d.generation),
		"downloading":   d.working(),
		"bytes_done":    d.bytes,
		"bytes_total":   d.total,
		"error":         d.problem,
		"cancelled":     d.state == "cancelled",
	}
}

func speechFiles(model, engine, variant string) (string, []string, error) {
	whisper := slices.Contains([]string{"tiny", "base", "small", "large-v3-turbo", "large-v3"}, model)
	switch engine {
	case "transformers", "":
		if whisper {
			model = "unsloth/whisper-" + model
		}
		if validRepo(model) {
			return model, nil, nil
		}
	case "gguf":
		if whisper {
			return "unslothai/whisper-" + model + "-GGUF", []string{"whisper-" + model + ".bin"}, nil
		}
	case "mtmd":
		for _, size := range []string{"0.6B", "1.7B"} {
			name := "Qwen3-ASR-" + size
			repo := "unslothai/" + name + "-GGUF"
			if strings.EqualFold(model, name) || strings.EqualFold(model, repo) {
				if variant == "" {
					variant = "Q8_0"
				}
				if strings.EqualFold(variant, "bf16") {
					variant = "bf16"
				}
				if variant != "Q8_0" && variant != "bf16" {
					break
				}
				file := name + "-" + variant + ".gguf"
				return repo, []string{file, "mmproj-" + file}, nil
			}
		}
	case "diarization":
		if model == "sortformer" {
			return audioRepo, []string{"Sortformer-Diar-4spk-v1-GGUF/sortformer-diar-4spk-v1-q8_0.gguf"}, nil
		}
	case "audiocpp":
		// This is a shared multi-model repository. Never fall back to
		// downloading all voices and precisions if an identifier is unknown.
		const repo = "audio-cpp/audio.cpp-gguf"
		model, suffix, _ := strings.Cut(model, ":")
		if variant == "" {
			variant = suffix
		}
		if variant == "" {
			variant = "Q8_0"
		}
		key := strings.ToLower(strings.TrimPrefix(model, repo+"/"))
		for _, name := range []string{"Qwen3-ASR-0.6B", "Qwen3-ASR-1.7B", "Parakeet-TDT-0.6B-v3", "Canary-180M-Flash", "Moonshine-Streaming", "Nemotron-3.5-ASR-Streaming-0.6B"} {
			folder := name + "-GGUF"
			stem := strings.ToLower(name)
			if strings.HasPrefix(key, "audiocpp-moonshine-") && name == "Moonshine-Streaming" {
				variant = strings.TrimPrefix(key, "audiocpp-moonshine-") + "/" + variant
			} else if key != strings.ToLower(folder) && key != "audiocpp-"+strings.ReplaceAll(stem, "-streaming-", "-") {
				continue
			}
			if name == "Moonshine-Streaming" && !strings.Contains(variant, "/") {
				variant = "tiny/" + variant
			}
			if !safeFile(variant) {
				break
			}
			return repo, []string{
				folder + "/" + stem + "-" + strings.ToLower(strings.ReplaceAll(variant, "/", "-")) + ".gguf",
			}, nil
		}
	}
	return "", nil, errors.New("无法确定转写模型的下载范围，请在模型库选择仓库和规格")
}

// Only the safe Transformers Whisper support set is allowed here. In
// particular, custom repositories must not introduce pickle checkpoints.
func (x manifest) whisperFiles() ([]string, error) {
	files := []string{"config.json"}
	weight := false
	for _, f := range x.Siblings {
		switch f.Name {
		case "generation_config.json",
			"preprocessor_config.json",
			"processor_config.json",
			"tokenizer.json",
			"tokenizer_config.json",
			"vocab.json",
			"merges.txt",
			"normalizer.json",
			"special_tokens_map.json",
			"added_tokens.json":
			files = append(files, f.Name)
		case "model.safetensors.index.json", "model.safetensors":
			weight = true
			files = append(files, f.Name)
		default:
			if strings.HasSuffix(f.Name, ".safetensors") && weightShard.MatchString(f.Name) {
				files = append(files, f.Name)
			}
		}
	}
	if !weight {
		return nil, errors.New("转写模型必须提供 Safetensors 权重")
	}
	return files, nil
}

func checkWhisper(root *os.Root, name string) error {
	var cfg struct {
		ModelType     string `json:"model_type"`
		Architectures []string
	}
	raw, err := root.ReadFile(name)
	if err != nil || json.Unmarshal(raw, &cfg) != nil ||
		!strings.EqualFold(cfg.ModelType, "whisper") &&
			!slices.Contains(cfg.Architectures, "WhisperForConditionalGeneration") {
		return errors.New("该仓库不是兼容的 Whisper 转写模型")
	}
	return nil
}
