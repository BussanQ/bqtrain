package native

import (
	"errors"
	"net/http"
	"runtime"
	"strings"

	"bqtrain/internal/engines"
)

const defaultEngineKey = "bq_default_engine"

func (s *Service) defaultEngineSettings(r *http.Request, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	switch r.Method {
	case "PUT":
		switch m["engine"] {
		case "auto",
			"llama.cpp",
			"mlx-lm",
			"mlx-vlm",
			"transformers",
			"splash",
			engines.VLLM,
			engines.SGLang,
			engines.ExLlama,
			engines.Strata:
			if engines.Server(str(m, "engine")) && !s.engineStore().Status(str(m, "engine")).Ready {
				return nil, errors.New("请先安装并检查所选推理引擎")
			}
			if err := s.set(defaultEngineKey, m["engine"]); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("请选择可用的推理引擎")
		}
	case "GET":
	default:
		return nil, noAccess
	}
	return M{"engine": s.defaultEngine()}, nil
}

func (s *Service) defaultEngine() string {
	v, _ := s.get(defaultEngineKey, "auto").(string)
	return v
}

type engineChoice struct {
	Engine string `json:"engine"`
	Reason string `json:"engine_reason,omitempty"`
}

// Only a global preference may fall back by format. An explicit or saved
// engine remains authoritative even if its runtime or weights are missing.
func chooseEngine(v weight, info, opts M, global string) engineChoice {
	switch e := str(opts, "engine"); e {
	case "llama_cpp", "llama-server":
		return engineChoice{Engine: "llama.cpp"}
	case "mlx":
		return engineChoice{Engine: "mlx-lm"}
	case "", "auto":
	default:
		return engineChoice{Engine: e}
	}
	text := (v.format == "mlx" || v.format == "safetensors") && info["vision_config"] != true &&
		info["model_file"] == nil &&
		opts["is_lora"] != true &&
		!v.splashDraft
	if kind := str(info, "adapter_engine"); kind != "" {
		return engineChoice{Engine: kind}
	}
	vision := info["vision_config"] == true && info["model_file"] == nil && !v.splashDraft
	auto := "unsupported"
	if v.format == "exl3" {
		auto = engines.ExLlama
	} else if v.format == "gguf" {
		auto = "llama.cpp"
	} else if vision && (v.format == "mlx" || v.format == "safetensors") {
		auto = "transformers"
		if v.format == "mlx" {
			auto = "mlx-vlm"
		}
	} else if text {
		auto = "mlx-lm"
		if v.format == "safetensors" && (runtime.GOOS != "darwin" || runtime.GOARCH != "arm64") {
			auto = "transformers"
		}
	}
	reason := ""
	switch global {
	case engines.VLLM, engines.SGLang, engines.ExLlama, engines.Strata:
		if e := managedFormat(global, v, info); e == nil {
			return engineChoice{Engine: global}
		} else {
			reason = e.Error()
		}
	case "transformers":
		if (text || vision) && v.format == "safetensors" && !v.partial {
			return engineChoice{Engine: global}
		}
		reason = "Transformers 需要本机 Safetensors 模型"
	case "llama.cpp":
		if auto != "llama.cpp" {
			reason = "llama.cpp 需要 GGUF 权重"
		}
	case "mlx-vlm":
		if vision && (v.format == "mlx" || v.format == "safetensors") && !v.partial {
			return engineChoice{Engine: global}
		}
		reason = "MLX-VLM 需要兼容的多模态模型"
	case "mlx-lm":
		if text && !v.partial && str(info, "model_type") != "" {
			return engineChoice{Engine: global}
		}
		reason = "MLX 需要完整的 MLX 或 Safetensors 文本模型，不支持自定义代码"
	case "splash":
		if _, err := checkSplash(v, info, opts); err == nil {
			return engineChoice{Engine: global}
		} else {
			reason = err.Error()
		}
	}
	if reason != "" {
		reason = "默认引擎不适用（" + reason + "），按格式使用 " + auto + "。"
	}
	return engineChoice{Engine: auto, Reason: reason}
}

func (s *Service) modelChoice(id, q string, opts M) engineChoice {
	if prefix, tail, ok := strings.Cut(id, ":"); ok && prefix == "npu" {
		engine, _, _ := strings.Cut(tail, ":")
		if engines.NPU(engine) {
			return engineChoice{Engine: engine}
		}
	}
	if e := str(opts, "engine"); e != "" && e != "auto" {
		return chooseEngine(weight{}, nil, opts, "auto")
	}
	global := s.defaultEngine()
	if gguf(id) && global != "splash" {
		return chooseEngine(weight{format: "gguf"}, nil, opts, global)
	}
	v, ok := s.checkpoint(id, q)
	if !ok {
		v, ok = s.find(id, q)
	}
	if !ok &&
		(gguf(id) || validRepo(id) && (strings.Contains(strings.ToLower(id), "gguf") || q != "" && !strings.Contains(strings.ToLower(id), "mlx"))) {
		v = weight{format: "gguf", partial: true}
	}
	var info M
	if ok {
		info, _ = v.metadata()
	}
	return chooseEngine(v, info, opts, global)
}
