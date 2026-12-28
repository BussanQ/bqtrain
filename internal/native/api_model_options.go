package native

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
)

// The UI selects an inventory identifier. Resolve paths and engine choices
// here. API payloads cannot pass file names or arbitrary runner arguments.
func (s *Service) switchCandidates() []M {
	out := []M{}
	profiles := obj(s.get(overrides, nil))
	global := s.defaultEngine()
	seen := map[string]bool{}
	for _, w := range s.inventory() {
		if w.partial || w.splashDraft || !filepath.IsAbs(w.path) || w.format == "gguf" && companion(w.path) != "" {
			continue
		}
		prefs, _ := resolveOverride(profiles, w.path, w.q, w.repo)
		row := s.describeWith(w, M{}, prefs, global)
		engine := str(row, "engine")
		if obj(row["capabilities"])["can_chat"] == false || engine == "unsupported" || engine == "" {
			continue
		}
		info := &server{file: w.path, id: w.path, repo: w.repo}
		if w.repo != "" && w.format != "gguf" {
			info.name = w.repo
		}
		id := info.publicID()
		if seen[id] {
			continue
		}
		stamp, e := modelFileStamp(w.path)
		if e != nil {
			continue
		}
		seen[id] = true
		saved := M{"context": num(prefs, "max_seq_length")}
		cache := str(prefs, "kv_cache_dtype")
		if cache == "" {
			cache = str(prefs, "cache_type_kv")
		}
		if engine == "llama.cpp" {
			saved["cache"] = cache
			saved["speculative"] = str(prefs, "speculative_type")
		}
		if engine == "mlx-lm" || engine == "mlx-vlm" {
			saved["cache"] = str(prefs, "mlx_kv_quant")
		}
		out = append(
			out,
			M{
				"id":      id,
				"name":    info.name,
				"label":   info.displayName(),
				"repo":    w.repo,
				"variant": w.q,
				"path":    w.path,
				"format":  w.format,
				"engine":  engine,
				"stamp":   stamp,
				"context": row["context_length"],
				"saved":   saved,
			},
		)
	}
	return out
}

func switchTuning(engine string, m M) (M, error) {
	result := M{}
	if m["context"] != nil {
		n := num(m, "context")
		if m["context"] != float64(n) || n < 0 || n > 1<<24 || n > 0 && n < 128 {
			return nil, errors.New("上下文长度请填 0 或 128 至 16777216 的整数")
		}
		if n > 0 {
			result["max_seq_length"] = n
		}
	}
	cache := str(m, "cache")
	if cache != "" && cache != "auto" {
		switch engine {
		case "llama.cpp":
			if !slices.Contains([]string{"f32", "f16", "bf16", "q8_0", "q4_0", "q4_1", "iq4_nl", "q5_0", "q5_1"}, cache) {
				return nil, errors.New("GGUF 缓存类型无效")
			}
			result["cache_type_kv"] = cache
		case "mlx-lm", "mlx-vlm":
			if !slices.Contains([]string{"off", "2", "3", "4", "5", "6", "8", "tq2", "tq3", "tq3.5", "tq4"}, cache) {
				return nil, errors.New("MLX 缓存类型无效")
			}
			result["mlx_kv_quant"] = cache
		default:
			return nil, errors.New("该引擎不支持覆盖 KV 缓存精度")
		}
	}
	if mode := str(m, "speculative"); mode != "" && mode != "auto" {
		if engine != "llama.cpp" ||
			!slices.Contains([]string{"off", "ngram", "mtp", "mtp+ngram", "dflash", "dspark", "eagle3"}, mode) {
			return nil, errors.New("该引擎不支持此推测模式")
		}
		result["speculative_type"] = mode
		if mode == "off" || mode == "ngram" {
			result["spec_draft_model"] = ""
		}
	}
	return result, nil
}

func setAlias(aliases M, id, alias string) error {
	alias = strings.TrimSpace(alias)
	if alias == "" {
		delete(aliases, id)
		return nil
	}
	if !modelAlias.MatchString(alias) || stableModelSuffix.MatchString(alias) {
		return errors.New("别名限 1 至 96 个英文字母、数字、下划线、点或短横线，不能与系统模型 ID 冲突")
	}
	for key, other := range aliases {
		if key != id && other == alias {
			return errors.New("别名已由其他模型使用")
		}
	}
	aliases[id] = alias
	return nil
}

func (s *Service) registerCandidate(m M) error {
	id := str(m, "id")
	var target M
	for _, item := range s.switchCandidates() {
		if item["id"] == id {
			target = item
			break
		}
	}
	if target == nil || target["stamp"] != m["stamp"] || target["engine"] != m["engine"] {
		return errors.New("本机权重或引擎选择已改变，请刷新后重新登记")
	}
	tuning, e := switchTuning(str(target, "engine"), m)
	if e != nil {
		return e
	}
	if ctx := num(tuning, "max_seq_length"); ctx > 0 {
		target["context"] = ctx
	} else if n := num(obj(target["saved"]), "context"); n > 0 {
		target["context"] = n
	}
	target["overrides"] = tuning
	delete(target, "saved")
	all := obj(s.get(switchRegistry, nil))
	all[id] = target
	aliases := obj(s.get("bq_model_aliases", nil))
	if err := setAlias(aliases, id, str(m, "alias")); err != nil {
		return err
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	for k, v := range map[string]M{switchRegistry: all, "bq_model_aliases": aliases} {
		if e = profileWrite(tx, k, v); e != nil {
			return e
		}
	}
	if !s.owner() {
		return noAccess
	}
	return tx.Commit()
}

func registeredOptions(item M) M {
	opts := M{
		"_registered":        registeredName(str(item, "name")),
		"_registered_repo":   registeredName(str(item, "repo")),
		"model_path":         item["path"],
		"gguf_variant":       item["variant"],
		"engine":             item["engine"],
		"use_saved_settings": true,
		"require_idle":       true,
		"task_local_only":    true,
	}
	if item["overrides"] == nil {
		// Earlier registrations deliberately pinned the running context.
		opts["max_seq_length"] = item["context"]
	} else {
		for _, k := range []string{"max_seq_length", "cache_type_kv", "mlx_kv_quant", "speculative_type", "spec_draft_model"} {
			if v, ok := obj(item["overrides"])[k]; ok {
				opts[k] = v
			}
		}
	}
	if item["engine"] == "splash" {
		opts["splash_download"] = false
	}
	return opts
}
