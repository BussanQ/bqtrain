package native

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

var pipelineChoices = map[string][]string{
	"speed_mode": {"off", "eager", "default", "max"},
	"attention_backend": {
		"auto",
		"native",
		"sdpa",
		"cudnn",
		"flash",
		"flash2",
		"flash3",
		"sage",
		"xformers",
		"flash_sdpa",
	},
	"text_encoder_quant": {"auto", "off", "none", "int8", "fp8", "fp8_dynamic", "nvfp4"},
	"transformer_quant":  {"auto", "off", "none", "int8", "fp8", "nvfp4", "mxfp8"},
	"transformer_cache":  {"off", "fbcache", "static"},
	"lora_fuse":          {"auto", "on", "off"},
}

func (t *trainingState) renderDevices(m M) (string, error) {
	if m["gpu_ids"] == nil {
		return "", nil
	}
	ids, ok := m["gpu_ids"].([]any)
	if !ok || len(ids) > len(t.gpuSelectors) {
		return "", errors.New("请选择当前可见的加速卡")
	}
	var order []string
	for _, v := range ids {
		if n, ok := v.(float64); !ok || n < 0 || n >= float64(len(t.gpuSelectors)) || math.Trunc(n) != n ||
			slices.Contains(order, t.gpuSelectors[int(n)]) {
			return "", errors.New("无效或重复的加速卡编号")
		} else {
			order = append(order, t.gpuSelectors[int(n)])
		}
	}
	if len(order) > 0 && !isAccelerator(t.device) {
		return "", errors.New("当前计算环境不能手动选择加速卡")
	}
	return strings.Join(order, ","), nil
}
func (s *Service) visualOptions(f mediaFamily, m M) (M, error) {
	out := M{}
	if !slices.Contains([]string{"", "auto", "fast", "balanced", "low_vram"}, str(m, "memory_mode")) {
		return nil, errors.New("未知显存策略")
	}
	for key, values := range pipelineChoices {
		if m[key] == nil {
			continue
		}
		v := str(m, key)
		if !slices.Contains(values, v) {
			return nil, fmt.Errorf("无效的加载选项 %s", key)
		}
		if (key == "text_encoder_quant" || key == "transformer_quant") &&
			!slices.Contains([]string{"off", "auto", "none", "int8"}, v) &&
			s.training.device != "cuda" {
			return nil, errors.New("选择的浮点量化模式需要兼容的 NVIDIA GPU")
		}
		if key == "attention_backend" && !slices.Contains([]string{"native", "sdpa", "auto"}, v) &&
			!isAccelerator(s.training.device) {
			return nil, errors.New("此注意力后端需要独立 GPU 和对应的计算库")
		}
		if key == "transformer_cache" && v != "off" && (f.name == "sd15" || f.name == "sdxl") {
			return nil, errors.New("UNet 模型不支持 Transformer 缓存")
		}
		out[key] = v
	}
	if m["transformer_cache_threshold"] != nil {
		if e := visualRange(m, "transformer_cache_threshold", 0, 1, false); e != nil {
			return nil, e
		}
		out["transformer_cache_threshold"] = m["transformer_cache_threshold"]
	}
	if m["gpu_ids"] != nil {
		if _, e := s.training.renderDevices(m); e != nil {
			return nil, e
		}
		if len(list(m["gpu_ids"])) > 1 {
			if strings.HasSuffix(f.pipeline, "ModularPipeline") || f.name == "moss-image" ||
				m["memory_mode"] == "balanced" ||
				m["memory_mode"] == "low_vram" {
				return nil, errors.New("多卡均衡分配需使用标准 Diffusers 管线，显存策略请选择自动或速度优先")
			}
			if s.training.device != "cuda" && s.training.device != "rocm" {
				return nil, errors.New("该多卡模式需要相同后端的 NVIDIA 或 AMD 显卡")
			}
		}
		out["gpu_ids"] = slices.Clone(list(m["gpu_ids"]))
	}
	return out, nil
}
