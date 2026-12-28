package native

import (
	"encoding/base64"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
)

const profileLink = "bqtrain://model-settings/v1#"

var portableEngineValues = map[string]string{
	"engine":                "auto llama.cpp mlx-lm mlx-vlm transformers splash vllm sglang strata exllamav3 flm lemonade",
	"text_precision":        "stored fp16 bf16 int4",
	"kv_cache_dtype":        "f16 bf16 q8_0 q4_0 q4_1 q5_0 q5_1 iq4_nl f32",
	"spec_draft_cache_type": "f16 bf16 q8_0 q4_0 q4_1 q5_0 q5_1 iq4_nl f32",
	"speculative_type":      "auto off mtp ngram mtp+ngram dflash dspark eagle3",
	"gpu_memory_mode":       "auto manual",
	"load_mode":             "auto mmap mlock mmap+mlock dio none",
	"mlx_kv_quant":          "auto 2 3 4 5 6 8 tq4 tq3.5 tq3 tq2",
	"engine_precision":      "auto bf16 fp16 fp8 int8 int4",
	"engine_parallelism":    "tensor pipeline data",
	"engine_kv_cache_dtype": "auto fp8",
	"engine_mtp":            "auto on off",
	"npu_power_mode":        "default powersaver balanced performance turbo",
}

// Share only values with a closed domain. Prompts, templates, credentials,
// local paths, arbitrary arguments and approval identifiers never cross
// workspaces, even if a caller handcrafts a link.
func portableOption(key string, value any) bool {
	if choices, found := portableEngineValues[key]; found {
		text, ok := value.(string)
		return ok && slices.Contains(strings.Fields(choices), text)
	}
	if _, number := loadLimits[key]; number && key != "n_ctx" {
		_, ok := value.(float64)
		return ok
	}
	switch key {
	case "disable_vision",
		"load_in_4bit",
		"mlx_preserve_dtype",
		"mlx_int8_prefill",
		"mlx_ane_prefill",
		"mlx_fast_verify",
		"tensor_parallel":
		_, ok := value.(bool)
		return ok
	case "gpu_ids", "tensor_split":
		return len(list(value)) > 0 && len(list(value)) <= 64
	case "mlx_ple_offload", "mlx_expert_offload":
		n, ok := value.(float64)
		return value == "off" || value == "auto" || ok && n >= 0 && n <= 1
	case "engine_gpu_memory_utilization",
		"splash_memory_gib",
		"engine_parallel_requests",
		"npu_prefill_chunk_len",
		"npu_img_pre_resize":
		n, ok := value.(float64)
		if !ok || n <= 0 || n > 1<<20 {
			return false
		}
		if key == "engine_gpu_memory_utilization" {
			return n <= 1
		}
		if key == "splash_memory_gib" {
			return true
		}
		return math.Trunc(n) == n
	}
	return false
}

func portableTuning(settings M, importing bool) (M, int, error) {
	if len(settings) == 0 || len(settings) > 96 {
		return nil, 0, errors.New("请选择需要分享的模型运行设置")
	}
	options := M{}
	omitted := 0
	for key, value := range settings {
		if !importing && (value == nil || value == "") {
			continue
		}
		if !importing && key == "cache_type_kv" {
			key = "kv_cache_dtype"
		}
		if !portableOption(key, value) {
			if importing {
				return nil, 0, errors.New("模型运行设置包含不允许导入的字段或无效值")
			}
			omitted++
			continue
		}
		if _, exists := options[key]; exists {
			return nil, 0, errors.New("模型运行设置中包含重复字段")
		}
		options[key] = value
	}
	if len(options) == 0 {
		return nil, 0, errors.New("没有可以分享的模型运行参数")
	}
	if e := validateNumbers(options); e != nil {
		return nil, 0, e
	}
	if err := validateLaunchSplit(options); err != nil {
		return nil, 0, err
	}
	return options, omitted, nil
}

func validateLaunchSplit(options M) error {
	weights := list(options["tensor_split"])
	devices := list(options["gpu_ids"])
	if len(weights) > 0 && (len(devices) != len(weights) || len(weights) < 2) {
		return errors.New("分配比例应与至少两个指定的 GPU 一一对应，且总和必须大于零。")
	}
	return nil
}

func decodeLaunchProfile(input string) (M, error) {
	invalid := errors.New("请输入完整的 BQTrain 模型设置链接或 JSON")
	raw := strings.TrimSpace(input)
	if len(raw) > 32768 {
		return nil, invalid
	}
	if value, ok := strings.CutPrefix(raw, profileLink); ok {
		b, e := base64.RawURLEncoding.Strict().DecodeString(value)
		if e != nil {
			return nil, invalid
		}
		raw = string(b)
	}
	// The strict decoder rejects duplicate keys. No repairs or execution.
	data, _, e := toolArguments(raw, false)
	if e != nil || len(data) != 3 || data["type"] != "bqtrain.model-settings" || data["version"] != float64(1) {
		return nil, invalid
	}
	options, _, e := portableTuning(obj(data["settings"]), true)
	return options, e
}

func (s *Service) modelTransfer(r *http.Request, m M) (M, error) {
	if r.Method != http.MethodPost || !s.owner() || s.member != nil || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	switch str(m, "action") {
	case "share":
		options, n, e := portableTuning(obj(m["settings"]), false)
		if e != nil {
			return nil, e
		}
		raw := encode(M{"type": "bqtrain.model-settings", "version": 1, "settings": options})
		if len(raw) > 20<<10 {
			return nil, errors.New("模型运行设置过大")
		}
		return M{
			"settings": options,
			"omitted":  n,
			"json":     raw,
			"link":     profileLink + base64.RawURLEncoding.EncodeToString([]byte(raw)),
		}, nil
	case "preview":
		options, e := decodeLaunchProfile(str(m, "data"))
		if e != nil {
			return nil, e
		}
		changes := M{}
		for _, v := range list(options["gpu_ids"]) {
			if int(v.(float64)) >= len(s.training.cards) {
				// A tensor weight is positional. Never silently remap it to another GPU.
				for _, key := range []string{"gpu_ids", "tensor_split", "tensor_parallel"} {
					if original, exists := options[key]; exists {
						changes[key] = original
						delete(options, key)
					}
				}
				break
			}
		}
		return M{"settings": options, "adjusted": changes}, nil
	default:
		return nil, errors.New("未知的模型设置操作")
	}
}
