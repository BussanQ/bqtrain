package native

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"bqtrain/internal/engines"
)

type managedPlan struct {
	onExit                    func()
	runtime                   engines.Runtime
	root, data, model, device string
	ids                       []string
	args                      []string
	info                      M
	toolParser                string
	parallel                  string
	fraction                  float64
	trusted                   *codeReview
	vision                    bool
	// NPU packages and named models use separate CLI and HTTP loading paths.
	tag    string
	family string
}

func (p *managedPlan) add(values ...string) { p.args = append(p.args, values...) }
func managedParser(engine string, info M) string {
	t := str(info, "tokenizer.chat_template")
	name := strings.ToLower(str(info, "model_type"))
	if !templateTools(t) {
		return ""
	}
	sg := engine == engines.SGLang
	switch {
	case strings.HasPrefix(name, "qwen") && strings.Contains(t, "<function="):
		return "qwen3_coder"
	case strings.HasPrefix(name, "qwen"):
		if sg {
			return "qwen"
		}
		return "hermes"
	case strings.HasPrefix(name, "llama"):
		if sg {
			return "llama3"
		}
		if strings.HasPrefix(name, "llama4") {
			return "llama4_json"
		}
		return "llama3_json"
	case strings.HasPrefix(name, "mistral") || strings.HasPrefix(name, "mixtral"):
		return "mistral"
	case strings.HasPrefix(name, "deepseek_v"):
		key := "deepseek_v3"
		for _, v := range []string{"v41", "v4", "v32", "v31"} {
			if strings.Contains(name, v) {
				key = "deepseek_" + v
				break
			}
		}
		if sg {
			return strings.ReplaceAll(key, "_", "")
		}
		return key
	case strings.Contains(t, "<tool_call>"):
		return "hermes"
	}
	return ""
}

func managedFormat(engine string, v weight, info M) error {
	if v.partial || v.splashDraft {
		return errors.New("需要完整的本机推理权重")
	}
	switch engine {
	case engines.Strata:
		if v.format != "gguf" || info["general.type"] == "adapter" || companion(v.path) != "" {
			return errors.New("Strata 需要支持的 GGUF 主模型")
		}
	case engines.ExLlama:
		if v.format != "safetensors" && v.format != "exl3" || v.format != "exl3" && str(info, "quant_method") != "" {
			return errors.New("ExLlamaV3 需要 EXL3 或未量化的 Safetensors 模型")
		}
	case engines.VLLM, engines.SGLang:
		if v.format != "safetensors" {
			return errors.New("vLLM 和 SGLang 需要 Safetensors 权重目录")
		}
	default:
		return noAccess
	}
	return nil
}

func (p *managedPlan) prepareGPU(t *trainingState, cards []M, m M, budget float64) error {
	id := p.runtime.ID
	if e := validateNumbers(m); e != nil {
		return e
	}
	if id == engines.Strata && p.device == "mlx" {
		if len(list(m["gpu_ids"])) > 0 {
			return errors.New("Mac 使用统一内存，无需指定 GPU 编号")
		}
		return nil
	}
	indexes := list(m["gpu_ids"])
	if len(indexes) == 0 {
		indexes = []any{float64(0)}
	}
	if len(indexes) > 64 {
		return errors.New("请选择至多 64 张卡")
	}
	if p.device != "cuda" && p.device != "rocm" {
		return errors.New("引擎需要可识别的 GPU")
	}
	p.fraction = min(.99, budget)
	if m["engine_gpu_memory_utilization"] != nil {
		if e := validateRange(m, "engine_gpu_memory_utilization", .05, .99, false); e != nil {
			return e
		}
		p.fraction = min(p.fraction, positiveMetric(m["engine_gpu_memory_utilization"]))
	}
	for _, n := range indexes {
		idx := int(n.(float64))
		if idx < 0 || idx >= len(t.gpuSelectors) || idx >= len(cards) {
			if idx == 0 && len(cards) == 0 && p.device == "rocm" && len(indexes) == 1 && len(list(m["gpu_ids"])) == 0 {
				// A standalone ROCm engine can be installed before training Python.
				p.fraction = min(.80, p.fraction)
				continue
			}
			return fmt.Errorf("无法选择 GPU %d，请重新检测显卡", idx)
		}
		p.ids = append(p.ids, t.gpuSelectors[idx])
		if id == engines.VLLM || id == engines.SGLang {
			total := positiveMetric(cards[idx]["total_gb"])
			if free, ok := cards[idx]["free_gb"].(float64); ok && total > 0 {
				p.fraction = min(p.fraction, (free-.5)/total)
			}
		}
	}
	if id == engines.Strata || id == engines.ExLlama {
		return nil
	}
	if p.fraction < .05 {
		return errors.New("所选显卡的可用空间不足，请释放显存后重试")
	}
	p.parallel = str(m, "engine_parallelism")
	if p.parallel == "" {
		p.parallel = "tensor"
	}
	count := len(indexes)
	switch p.parallel {
	case "tensor":
		if count > 1 {
			for _, field := range []string{"attention.head_count", "embedding_length", "attention.head_count_kv"} {
				if dim := num(p.info, field); dim > 0 && dim%count != 0 &&
					!(field == "attention.head_count_kv" && count%dim == 0) {
					return fmt.Errorf("模型 %s 为 %d，无法在 %d 张卡上进行张量并行", field, dim, count)
				}
			}
		}
	case "pipeline":
		if n := num(p.info, "block_count"); n > 0 && count > n {
			return errors.New("流水线卡数超过层数")
		}
	case "data":
	default:
		return errors.New("不支持此并行方式")
	}
	flag := map[string]string{"tensor": "--tensor-parallel-size", "pipeline": "--pipeline-parallel-size", "data": "--data-parallel-size"}[p.parallel]
	if id == engines.SGLang {
		flag = map[string]string{"tensor": "--tp-size", "pipeline": "--pp-size", "data": "--dp-size"}[p.parallel]
	}
	p.add(flag, strconv.Itoa(count))
	fraction := strconv.FormatFloat(math.Floor(p.fraction*1000)/1000, 'f', 3, 64)
	if id == engines.SGLang {
		p.add("--mem-fraction-static", fraction)
	} else {
		p.add("--gpu-memory-utilization", fraction)
	}
	return nil
}

func (p *managedPlan) options(m M) error {
	id := p.runtime.ID
	if n := num(m, "max_seq_length"); n > 0 && num(p.info, "context_length") > 0 && n > window(p.info) {
		return fmt.Errorf("上下文超过模型配置的 %d 个词元", window(p.info))
	}
	p.vision = p.info["vision_config"] == true && m["disable_vision"] != true
	if id == engines.Strata {
		mtp := str(m, "engine_mtp")
		if mtp == "" {
			mtp = "auto"
		}
		if !slices.Contains([]string{"auto", "off", "on"}, mtp) {
			return errors.New("草稿层选项无效")
		}
		p.add("--mtp", mtp)
		if m["engine_parallel_requests"] != nil {
			if e := validateRange(m, "engine_parallel_requests", 1, 64, true); e != nil {
				return e
			}
			p.add("--parallel", strconv.Itoa(num(m, "engine_parallel_requests")))
		}
		return nil
	}
	if id == engines.ExLlama {
		return nil
	}
	sg := id == engines.SGLang
	precision := str(m, "engine_precision")
	if precision != "" && precision != "auto" && str(p.info, "quant_method") != "" {
		return errors.New("已量化模型请使用模型默认精度")
	}
	switch precision {
	case "", "auto":
	case "fp16":
		p.add("--dtype", "float16")
	case "bf16":
		p.add("--dtype", "bfloat16")
	case "fp8":
		p.add("--quantization", "fp8")
	case "int8":
		if sg {
			return errors.New("此 SGLang 版本不支持载入时转换 INT8，请选择预量化模型或 vLLM")
		}
		p.add("--quantization", "int8_per_channel_weight_only")
	case "int4":
		if p.device != "cuda" {
			return errors.New("载入时 INT4 需要 CUDA bitsandbytes")
		}
		p.add("--quantization", "bitsandbytes", "--load-format", "bitsandbytes")
	default:
		return errors.New("不支持此推理精度")
	}
	switch str(m, "engine_kv_cache_dtype") {
	case "", "auto":
	case "fp8":
		if sg {
			p.add("--kv-cache-dtype", "fp8_e4m3")
		} else {
			p.add("--kv-cache-dtype", "fp8", "--calculate-kv-scales")
		}
	default:
		return errors.New("KV 缓存精度无效")
	}
	if m["engine_seed"] != nil {
		flag := "--seed"
		if sg {
			flag = "--random-seed"
		}
		p.add(flag, strconv.Itoa(num(m, "engine_seed")))
	}
	if !p.vision && p.info["vision_config"] == true {
		if sg {
			p.add("--language-model-only")
		} else {
			p.add("--limit-mm-per-prompt", `{"image":0,"video":0,"audio":0}`)
		}
	}
	p.toolParser = managedParser(id, p.info)
	if p.toolParser != "" {
		if !sg {
			p.add("--enable-auto-tool-choice")
		}
		p.add("--tool-call-parser", p.toolParser)
	}
	return nil
}
