package native

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Match the decoder types supported by unsloth_zoo.speculative. Unknown
// configurations are not treated as supported by the UI probe.
func drafterSupport(kind string, layers int) M {
	eagle := slices.Contains(
		[]string{
			"llama",
			"mistral",
			"qwen3",
			"qwen3_moe",
			"qwen3_5",
			"qwen3_5_text",
			"qwen3_5_moe",
			"qwen3_5_moe_text",
			"qwen3_next",
			"gemma4",
			"gemma4_text",
			"gpt_oss",
			"nemotron_h",
			"minimax_m2",
		},
		kind,
	) &&
		(layers == 0 || layers >= 4)
	mtp := slices.Contains(
		[]string{
			"qwen3_5",
			"qwen3_5_text",
			"qwen3_5_moe",
			"qwen3_5_moe_text",
			"qwen3_next",
			"glm4_moe",
			"glm4_moe_lite",
			"deepseek_v3",
			"deepseek_v32",
			"glm_moe_dsa",
			"hy_v3",
			"exaone_moe",
		},
		kind,
	)
	dspark := kind == "qwen3" || kind == "qwen3_moe"
	strategy, reason := "", "模型架构暂不支持草稿训练"
	if eagle {
		strategy, reason = "eagle3", "可训练 EAGLE-3 草稿模型"
	}
	if mtp {
		strategy, reason = "mtp", "可训练 MTP 草稿头"
	}
	if dspark {
		reason += "，也可选择 DSpark"
	}
	return M{
		"supported":      strategy != "",
		"reason":         reason,
		"strategy":       strategy,
		"has_native_mtp": mtp,
		"dspark":         dspark,
		"eagle3":         eagle,
	}
}
func (s *Service) drafterCapability(r *http.Request) (M, error) {
	if s.training.device == "cpu" {
		return M{"supported": false, "reason": "当前 CPU 环境未安装 Unsloth 计算库"}, nil
	}
	q := r.URL.Query()
	id := q.Get("model_name")
	if id == "" {
		return nil, errors.New("请选择一个语言模型")
	}
	data, err := s.trainingModel(r, "models/config/"+id, nil)
	if err != nil {
		return nil, err
	}
	return drafterSupport(str(data, "model_type"), num(data, "num_hidden_layers")), nil
}

func (s *Service) validateDrafter(m M) error {
	if m["drafter"] == nil {
		return nil
	}
	d := obj(m["drafter"])
	if d["enabled"] == false {
		delete(m, "drafter")
		return nil
	}
	if d["enabled"] != true || s.training.device == "cpu" || str(m, "training_type") == "Continued Pretraining" ||
		str(m, "rl_method") != "" ||
		m["is_dataset_audio"] == true ||
		m["is_dataset_image"] == true ||
		m["is_embedding"] == true ||
		m["is_decision"] == true ||
		str(m, "parallel_mode") != "single" ||
		str(m, "_gguf_dir") != "" {
		return errors.New("草稿模型需要单设备文本 LoRA 或全量微调和 Unsloth 计算库")
	}
	if str(d, "strategy") == "" {
		d["strategy"] = "auto"
	}
	strategy := str(d, "strategy")
	switch strategy {
	case "auto", "eagle3", "mtp", "dspark":
	default:
		return errors.New("无效的草稿策略")
	}
	switch str(d, "data_source") {
	case "", "dataset", "regenerate":
	default:
		return errors.New("无效的草稿样本来源")
	}
	if e := validateRange(d, "max_examples", 1, 100000, true); e != nil {
		return e
	}
	if e := validateRange(d, "epochs", 0.1, 20, false); e != nil {
		return e
	}
	if e := validateRange(d, "draft_steps", 1, 8, true); e != nil {
		return e
	}
	if e := validateRange(d, "learning_rate", 1e-12, 1, false); e != nil {
		return e
	}
	path := str(m, "model_local_path")
	if path == "" {
		path = str(m, "model_name")
	}
	if filepath.IsAbs(path) {
		cfg := textConfig(configAt(join(path, "config.json")))
		if kind := str(cfg, "model_type"); kind != "" {
			support := drafterSupport(kind, num(cfg, "num_hidden_layers"))
			field := map[string]string{"auto": "supported", "mtp": "has_native_mtp", "eagle3": "eagle3", "dspark": "dspark"}
			if support[field[strategy]] != true {
				return fmt.Errorf("基础模型 %s 不支持所选草稿策略", kind)
			}
		}
	}
	return nil
}

func textConfig(cfg M) M {
	if text := obj(cfg["text_config"]); len(text) > 0 {
		return text
	}
	return cfg
}

// A separate worker starts only after the main trainer exits. Keep its
// metrics and lifecycle independent of the main model's checkpoints.
func (s *Service) trainDrafter(ctx context.Context, j *trainingJob, m M) (stopped bool, err error) {
	t := &s.training
	t.Lock()
	j.run["model_saved"] = true
	if j.stopping {
		t.Unlock()
		return true, nil
	}
	j.phase, j.message = "training_drafter", "主模型已保存，正在加载草稿训练库"
	j.pid = 0
	info := M{"strategy": str(obj(m["drafter"]), "strategy"), "status": "running"}
	j.details["drafter"], j.run["drafter"] = info, info
	j.signal()
	err = s.persistTraining(j)
	t.Unlock()
	if err != nil {
		return false, err
	}
	defer func() {
		t.Lock()
		defer t.Unlock()
		final := maps.Clone(obj(j.run["drafter"]))
		switch {
		case stopped || ctx.Err() != nil:
			final["status"] = "stopped"
		case err != nil:
			final["status"] = "failed"
			final["error"] = err.Error()
		default:
			final["status"] = "completed"
		}
		j.details["drafter"], j.run["drafter"] = final, final
	}()
	tmp, e := os.MkdirTemp(j.dir, ".drafter-*")
	if e != nil {
		return false, e
	}
	defer os.RemoveAll(tmp)
	data := maps.Clone(m)
	data["_draft_dir"] = tmp
	result, e := s.runWorker(ctx, "draft", data, func(pid int) { t.Lock(); j.pid = pid; t.Unlock() }, func(event M) error {
		if event["event"] != "draft" {
			return nil
		}
		t.Lock()
		defer t.Unlock()
		if !j.stopping {
			j.message = str(event, "message")
		}
		next := maps.Clone(obj(j.run["drafter"]))
		for _, key := range strings.Fields("strategy step total_steps loss") {
			if v := event[key]; v != nil {
				next[key] = v
			}
		}
		j.details["drafter"], j.run["drafter"] = next, next
		j.signal()
		return s.persistTraining(j)
	})
	if e != nil {
		return false, e
	}
	stopped = result["stopped"] == true
	if stopped && result["strategy"] == nil {
		return true, nil
	}
	files := []string{"model.safetensors", "config.json"}
	if result["strategy"] == "mtp" {
		files = []string{"mtp_head.safetensors", "mtp_head.json"}
	}
	for _, name := range files {
		if !nonemptyWeight(join(tmp, name)) {
			return false, errors.New("草稿模型文件不完整")
		}
	}
	path := join(j.dir, "drafter")
	if e := os.Rename(tmp, path); e != nil {
		return false, e
	}
	t.Lock()
	last := maps.Clone(obj(j.run["drafter"]))
	last["path"], last["samples"], last["strategy"] = path, result["samples"], result["strategy"]
	j.details["drafter"], j.run["drafter"] = last, last
	t.Unlock()
	return stopped, nil
}
