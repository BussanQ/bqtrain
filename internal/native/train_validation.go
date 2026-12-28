package native

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
)

// Optional numeric inputs are JSON numbers. An explicit zero must retain its
// meaning (e.g. disabled warmup, evaluation, or periodic checkpoints).
func validateRange(m M, key string, low, high float64, integer bool) error {
	if m[key] == nil {
		return nil
	}
	n, ok := m[key].(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) || n < low || n > high || integer && math.Trunc(n) != n {
		return fmt.Errorf("训练参数 %s 超出范围", key)
	}
	return nil
}

func validateTrainingOptions(kind int, m M, backend string) error {
	for _, key := range []string{"lora_dropout", "adam_beta1", "adam_beta2", "ema_decay"} {
		if e := validateRange(m, key, 0, math.Nextafter(1, 0), false); e != nil {
			return e
		}
	}
	for _, key := range []string{"eval_steps", "warmup_ratio", "label_smoothing_factor", "qat_distill", "cfg_dropout"} {
		if e := validateRange(m, key, 0, 1, false); e != nil {
			return e
		}
	}
	for _, key := range []string{"max_grad_norm", "max_grad_leaf_norm", "max_grad_value", "neftune_noise_alpha", "weight_decay"} {
		if e := validateRange(m, key, 0, 1e6, false); e != nil {
			return e
		}
	}
	for _, key := range []string{"random_seed", "seed"} {
		if e := validateRange(m, key, 0, math.MaxUint32, true); e != nil {
			return e
		}
	}
	if e := validateRange(m, "lora_alpha", 1, 32768, true); e != nil {
		return e
	}
	if kind == 1 {
		for key, hi := range map[string]float64{"train_batch_size": 64, "gradient_accumulation_steps": 256, "cache_variants": 16, "lora_rank": 320} {
			if e := validateRange(m, key, 1, hi, true); e != nil {
				return e
			}
		}
		if e := validateRange(m, "resolution", 64, 2048, true); e != nil {
			return e
		}
		if e := validateRange(m, "sample_every", 0, 100000, true); e != nil {
			return e
		}
		if e := validateRange(m, "lr_warmup_steps", 0, 1000000, true); e != nil {
			return e
		}
		if m["flow_shift"] != "auto" {
			if e := validateRange(m, "flow_shift", 0.0001, 1e6, false); e != nil {
				return e
			}
		}
		if len(list(m["sample_prompts"])) > 4 {
			return errors.New("最多可设置 4 条预览提示词")
		}
		return nil
	}
	for _, key := range []string{"dataset_slice_start", "dataset_slice_end", "early_stopping_patience", "warmup_steps"} {
		if e := validateRange(m, key, 0, 1e9, true); e != nil {
			return e
		}
	}
	if m["dataset_slice_end"] != nil && num(m, "dataset_slice_end") < num(m, "dataset_slice_start") {
		return errors.New("训练数据结束行不能小于起始行")
	}
	if m["max_seq_length"] != nil && num(m, "max_seq_length") < 2 {
		return errors.New("序列长度至少为两个词元")
	}
	if e := validateRange(m, "loraplus_lr_ratio", math.SmallestNonzeroFloat64, 1024, false); e != nil {
		return e
	}
	if e := validateRange(m, "embedding_learning_rate", math.SmallestNonzeroFloat64, math.Nextafter(1, 0), false); e != nil {
		return e
	}
	if m["training_type"] == "Continued Pretraining" && m["target_modules"] != nil {
		hasProjection := false
		for _, target := range list(m["target_modules"]) {
			name, _ := target.(string)
			if strings.TrimSpace(name) != "" && name != "lm_head" && name != "embed_tokens" {
				hasProjection = true
			}
		}
		if !hasProjection {
			return errors.New("继续预训练至少需要一个投影模块，例如 q_proj")
		}
	}
	switch str(m, "rl_method") {
	case "kto", "orpo", "dpo":
		pref := obj(m["preference"])
		if e := validateRange(pref, "beta", math.SmallestNonzeroFloat64, 10, false); e != nil {
			return e
		}
		limit := 131072
		if seq := num(m, "max_seq_length"); seq > 0 {
			limit = min(seq-1, limit)
		}
		if e := validateRange(pref, "max_prompt_length", 8, float64(limit), true); e != nil {
			return e
		}
		if m["rl_method"] == "kto" {
			if num(m, "batch_size") < 2 && pref["loss_type"] != "apo_zero_unpaired" {
				return errors.New("KTO 每批至少需要两条样本。")
			}
			for _, key := range []string{"desirable_weight", "undesirable_weight"} {
				if e := validateRange(pref, key, math.SmallestNonzeroFloat64, 100, false); e != nil {
					return e
				}
			}
		}
	}
	active := func(keys ...string) int {
		n := 0
		for _, k := range keys {
			if m[k] == true {
				n++
			}
		}
		return n
	}
	if active("is_decision", "is_embedding", "is_dataset_audio", "is_dataset_image") > 1 {
		return errors.New("请选择一种训练任务类型")
	}
	if active("use_dora", "use_rslora", "use_pissa", "use_loftq") > 1 {
		return errors.New("请只选择一种 LoRA 变体")
	}
	if m["is_embedding"] == true && m["use_pissa"] == true {
		return errors.New("嵌入模型暂不支持 PiSSA")
	}
	if str(m, "model_subfolder") != "" && m["is_decision"] != true {
		return errors.New("模型子目录仅适用于决策任务")
	}
	if m["async_checkpoint"] == true &&
		(backend != "cuda" || num(m, "save_steps") == 0 || distributedMode(str(m, "parallel_mode"))) {
		return errors.New("异步保存需要非 DDP 的 CUDA 训练和定期检查点")
	}
	if backend != "cuda" &&
		(m["offload_optimizer_state"] == true || m["offload_layers"] != nil && m["offload_layers"] != float64(0)) {
		return errors.New("层卸载和优化器状态卸载需要 CUDA")
	}
	if m["offload_layers"] != "auto" {
		if err := validateRange(m, "offload_layers", 0, 1024, true); err != nil {
			return err
		}
	}
	if v := m["prefetch_depth"]; v != nil && v != "auto" {
		if err := validateRange(m, "prefetch_depth", 1, 8, true); err != nil {
			return err
		}
	}
	if e := validateRange(m, "offload_vram_gb", 0.01, 4096, false); e != nil {
		return e
	}
	for _, v := range list(m["offload_vram_gb_per_device"]) {
		if e := validateRange(M{"offload_vram_gb_per_device": v}, "offload_vram_gb_per_device", 0.01, 4096, false); e != nil {
			return e
		}
	}
	if m["enable_tensorboard"] == true && str(m, "tensorboard_dir") != "" && !filepath.IsAbs(str(m, "tensorboard_dir")) &&
		!filepath.IsLocal(str(m, "tensorboard_dir")) {
		return errors.New("请为 TensorBoard 选择完整目录或训练目录下的相对路径")
	}
	if str(m, "rl_method") == "grpo" {
		return validateGRPO(m, backend)
	}
	return nil
}

func validateGRPO(m M, backend string) error {
	opts := obj(m["grpo"])
	n := num(opts, "num_generations")
	if n < 2 || n > 64 || opts["num_generations"] != float64(n) ||
		max(1, num(m, "batch_size"))*max(1, num(m, "gradient_accumulation_steps"))%n != 0 {
		return errors.New("GRPO 每组生成数应为 2 到 64 之间的整数，且能整除每步总样本数")
	}
	for _, key := range []string{"max_prompt_length", "max_completion_length"} {
		if e := validateRange(opts, key, 8, 131072, true); e != nil {
			return e
		}
	}
	if seq := num(m, "max_seq_length"); seq > 0 &&
		max(1, num(opts, "max_prompt_length"))+num(opts, "max_completion_length") > seq {
		return errors.New("提示和回答长度之和不能超过序列长度")
	}
	if e := validateRange(opts, "temperature", 0.01, 4, false); e != nil {
		return e
	}
	if e := validateRange(opts, "beta", 0, 10, false); e != nil {
		return e
	}
	if opts["use_vllm"] == true {
		if backend != "cuda" {
			return errors.New("vLLM 生成需要 CUDA")
		}
		if e := validateRange(opts, "vllm_gpu_memory_utilization", 0.051, 0.959, false); e != nil {
			return e
		}
	}
	if cap := str(opts, "kl_cap"); cap != "" &&
		(backend != "cuda" || cap != "clamp" && cap != "linear" && cap != "none") {
		return errors.New("所选 KL 截断方式需要支持它的 CUDA 训练库")
	}
	rules := list(opts["rewards"])
	if len(rules) == 0 || len(rules) > 8 {
		return errors.New("请为 GRPO 配置 1 至 8 条奖励规则")
	}
	nonzero := false
	for _, r := range rules {
		rule := obj(r)
		if weight, present := rule["weight"]; present {
			if weight == nil || validateRange(rule, "weight", -100, 100, false) != nil {
				return errors.New("GRPO 奖励权重必须在 -100 到 100 之间")
			}
			nonzero = nonzero || weight != float64(0)
		} else {
			nonzero = true
		}
		switch str(rule, "type") {
		case "xml_format", "exact_match":
		case "numeric_match":
			if e := validateRange(rule, "tolerance", 0, 1e15, false); e != nil {
				return e
			}
		case "length_penalty":
			if rule["target_chars"] == nil || validateRange(rule, "target_chars", 1, 1e7, true) != nil {
				return errors.New("长度奖励需要有效的目标字符数")
			}
		case "regex_match":
			if pattern := strings.TrimSpace(str(rule, "pattern")); pattern == "" || len(pattern) > 4096 {
				return errors.New("请填写有效的匹配表达式")
			}
		default:
			return errors.New("未知的 GRPO 奖励规则")
		}
	}
	if !nonzero {
		return errors.New("至少一项 GRPO 奖励的权重需要非零")
	}
	return nil
}
