package native

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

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
	draft, err := s.mlxDraft(m)
	if err != nil {
		return nil, nil, err
	}
	if draft != nil {
		model.size += draft.size
	}
	plan, err := planMLX(model, info, m)
	if err != nil {
		return nil, nil, err
	}
	if plan != nil {
		opts["acceleration"] = plan
	}
	if err := mlxCacheOptions(opts, m, info); err != nil {
		return nil, nil, err
	}
	if draft == nil {
		return opts, nil, nil
	}
	opts["draft"], opts["depth"] = draft.path, max(1, num(m, "spec_draft_n_max"))
	if m["spec_draft_n_max"] == nil {
		opts["depth"] = 3
	}
	return opts, draft, nil
}

func (s *Service) mlxDraft(m M) (*weight, error) {
	id := strings.TrimSpace(str(m, "spec_draft_model"))
	if id == "" {
		return nil, nil
	}
	draft, ok := s.checkpoint(id, "")
	if !ok || draft.partial || !filepath.IsAbs(draft.path) || draft.format == "adapter" ||
		!draft.supportsTextEngine("mlx-lm") {
		return nil, errors.New("草稿模型需要完整的本机 MLX 文本权重")
	}
	metadata, e := draft.metadata()
	if e != nil || metadata["model_file"] != nil || metadata["vision_config"] == true {
		return nil, errors.New("不能使用自定义实现或视觉基座作为文本草稿")
	}
	return &draft, nil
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
