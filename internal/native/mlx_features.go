package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const mlxProbeScript = `import json,sys
from pathlib import Path
result = {}
try:
    from unsloth_zoo.mlx.inference import int8_prefill_checkpoint_available,fast_verify_checkpoint_available
    from unsloth_zoo.mlx.ane import ane_prefill_checkpoint_available
    for k,fn in (("mlx_int8_prefill",int8_prefill_checkpoint_available),("mlx_ane_prefill",ane_prefill_checkpoint_available),("mlx_fast_verify",fast_verify_checkpoint_available)):
        try:
            result[k]=fn(Path(sys.argv[1]))._asdict()
        except Exception as e:
            result[k]={"available":False,"reason":type(e).__name__}
except ImportError:
    result["missing"]="unsloth_zoo.mlx"
print("BQ_MLX "+json.dumps(result))`

func (s *Service) mlxFeatures(r *http.Request, m M) (M, error) {
	if !s.owner() || r.Method != "POST" {
		return nil, noAccess
	}
	path := str(m, "model_path")
	v, ok := s.checkpoint(path, str(m, "gguf_variant"))
	if runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" || !ok || v.partial || !v.supportsTextEngine("mlx-lm") {
		return nil, errors.New("需要 Apple Silicon 和完整的本机 MLX 文本模型")
	}
	path = v.path
	if base, _ := v.adapterBase(); base != "" {
		path = base
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	py := s.mlxPython()
	if e := checkPython(py); e != nil {
		return nil, e
	}
	cmd := exec.CommandContext(ctx, py, "-IB", "-c", mlxProbeScript, path)
	cmd.Env = append(mlxEnv(), "UNSLOTH_DISABLE_STATISTICS=1")
	data, err := cmd.Output()
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			var result M
			if payload, ok := strings.CutPrefix(line, "BQ_MLX "); ok && json.Unmarshal([]byte(payload), &result) == nil {
				return result, nil
			}
		}
	}
	return nil, errors.New("无法检查 MLX 加速功能，请确认所选推理解释器包含 unsloth_zoo")
}

func (s *Service) textOptions(engine string, model weight, info, m M) (M, *weight, error) {
	opts := M{
		"template":  str(m, "chat_template_override"),
		"processor": info["vision_config"] == true,
		"images":    info["vision_config"] == true && m["disable_vision"] != true,
	}
	if str(opts, "template") == "" && info["vision_config"] == true {
		opts["template"] = str(info, "tokenizer.chat_template")
	}
	if precision := str(m, "text_precision"); precision != "" && precision != "stored" {
		if model.format == "adapter" || info["quantized"] == true {
			return nil, nil, errors.New("适配器与已量化模型需要保留原始精度")
		}
		if !slices.Contains([]string{"fp16", "bf16", "int4"}, precision) {
			return nil, nil, errors.New("不支持的本机模型精度")
		}
		if engine == "mlx-vlm" {
			return nil, nil, errors.New("MLX-VLM 请使用保存的精度")
		}
		if engine == "transformers" && precision == "int4" && !isAccelerator(s.training.device) {
			return nil, nil, errors.New("Transformers 4 位加载需要 GPU 和 bitsandbytes")
		}
		opts["precision"] = precision
	}
	if engine == "mlx-vlm" {
		if info["vision_config"] != true {
			return nil, nil, errors.New("请选择 MLX 视觉模型")
		}
		return opts, nil, mlxCacheOptions(opts, m, info)
	}
	if engine == "transformers" {
		if len(list(m["gpu_ids"])) > 0 {
			if !isAccelerator(s.training.device) {
				return nil, nil, errors.New("未找到所选计算设备")
			}
			plan := M{"gpu_ids": m["gpu_ids"]}
			mask, e := s.training.workerDevices(plan)
			if e != nil {
				return nil, nil, e
			}
			opts["devices"] = mask
			opts["device_type"] = s.training.device
			opts["parallel"] = len(list(m["gpu_ids"])) > 1
		}
		return opts, nil, nil
	}
	for _, key := range []string{"mlx_expert_offload", "mlx_ple_offload"} {
		if m[key] == nil {
			continue
		}
		if str(m, key) != "auto" && str(m, key) != "off" {
			if e := validateRange(m, key, 0, 1, false); e != nil {
				return nil, nil, e
			}
			if model.format == "adapter" && m[key] != float64(0) {
				return nil, nil, errors.New("MLX 适配器不能使用磁盘卸载")
			}
		}
		opts[key] = m[key]
	}
	for _, key := range []string{"mlx_int8_prefill", "mlx_ane_prefill", "mlx_preserve_dtype", "mlx_fast_verify"} {
		opts[key] = m[key] == true
	}
	if opts["mlx_int8_prefill"] == true && opts["mlx_ane_prefill"] == true {
		return nil, nil, errors.New("INT8 预填充与 ANE 预填充请只选择一种")
	}
	if err := mlxCacheOptions(opts, m, info); err != nil {
		return nil, nil, err
	}
	id := strings.TrimSpace(str(m, "spec_draft_model"))
	if id == "" {
		if m["mlx_fast_verify"] == true {
			return nil, nil, errors.New("快速验证需要先指定草稿模型")
		}
		return opts, nil, nil
	}
	draft, ok := s.checkpoint(id, "")
	if !ok || draft.partial || !filepath.IsAbs(draft.path) || draft.format == "adapter" ||
		!draft.supportsTextEngine("mlx-lm") {
		return nil, nil, errors.New("草稿模型需要完整的本机 MLX 文本权重")
	}
	metadata, e := draft.metadata()
	if e != nil || metadata["model_file"] != nil || metadata["vision_config"] == true {
		return nil, nil, errors.New("不能使用自定义实现或视觉基座作为文本草稿")
	}
	opts["draft"], opts["depth"] = draft.path, max(1, num(m, "spec_draft_n_max"))
	if m["spec_draft_n_max"] == nil {
		opts["depth"] = 3
	}
	return opts, &draft, nil
}

func mlxCacheOptions(opts, m, info M) error {
	mode := str(m, "mlx_kv_quant")
	switch mode {
	case "", "auto", "off":
		return nil
	case "tq2", "tq3", "tq3.5", "tq4":
		opts["turbo_bits"] = strings.TrimPrefix(mode, "tq")
		return nil
	}
	if !slices.Contains([]string{"2", "3", "4", "5", "6", "8"}, mode) {
		return errors.New("不支持此 MLX KV 缓存量化方式")
	}
	dim := num(info, "head_dim")
	if dim == 0 {
		dim = num(info, "embedding_length") / max(1, num(info, "attention.head_count"))
	}
	if dim == 0 || dim%32 != 0 {
		return errors.New("MLX 缓存量化需要能被 32 整除的注意力头维度")
	}
	group := 64
	if dim%64 != 0 {
		group = 32
	}
	opts["kv_bits"], opts["kv_group_size"] = mode, group
	return nil
}
