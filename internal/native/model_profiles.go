package native

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Only durable tuning options are portable between launches. In particular,
// a download, custom code, or one-time authorization is never a preference.
func launchTuning(m M) M {
	out := M{}
	for _, key := range strings.Fields(`engine max_seq_length disable_vision text_precision load_in_4bit idle_seconds
 llama_extra_args kv_cache_dtype cache_type_kv gpu_ids gpu_layers gpu_memory_mode n_cpu_moe tensor_split tensor_parallel
 n_parallel n_batch n_ubatch load_mode speculative_type spec_draft_n_max spec_draft_model spec_draft_cache_type ctx_checkpoints
 cache_ram reasoning_budget reasoning_budget_message chat_template_override engram_precision
 mlx_kv_quant mlx_ple_offload mlx_expert_offload mlx_int8_prefill mlx_ane_prefill mlx_fast_verify mlx_preserve_dtype
 engine_precision engine_parallelism engine_kv_cache_dtype engine_seed engine_gpu_memory_utilization engine_mtp engine_parallel_requests
 npu_family npu_power_mode npu_prefill_chunk_len npu_img_pre_resize splash_draft splash_memory_gib
 mirrors_server_tuning mirrors_reasoning_budget mirrors_spec_draft_model mirrors_engram_precision`) {
		if m[key] != nil {
			out[key] = m[key]
		}
	}
	if out["cache_type_kv"] != nil {
		out["kv_cache_dtype"] = out["cache_type_kv"]
		delete(out, "cache_type_kv")
	}
	return out
}
func profileKey(model string) string {
	return fmt.Sprintf("bq_model_profiles_%x", sha256.Sum256([]byte(model)))
}
func profileWrite(tx *sql.Tx, key string, value M) error {
	_, e := tx.Exec(
		"INSERT INTO app_settings(key,value_json,updated_at) VALUES(?,?,datetime('now')) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at",
		key,
		encode(value),
	)
	return e
}

// settingsMu serializes updates with the existing model override editor.
// The active snapshot and its named entry are committed together.
func (s *Service) profilesHTTP(r *http.Request, m M) (any, error) {
	if !s.owner() || s.member != nil || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	model := str(m, "model_id")
	if r.Method == "GET" {
		model = r.URL.Query().Get("model_id")
	}
	if model == "" || len(model) > 8192 || strings.ContainsAny(model, "\x00\n\r") {
		return nil, noAccess
	}
	key := profileKey(model)
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	registry := settingMap(tx, key)
	rows := list(registry["profiles"])
	if rows == nil {
		rows = []any{}
	}
	all := settingMap(tx, overrides)
	active := obj(all[model])
	if r.Method != "GET" {
		if r.Method != "POST" || str(registry, "version") != str(m, "version") {
			return nil, errors.New("模型设置已发生变化，请重新读取")
		}
		id := str(m, "id")
		idx := slices.IndexFunc(rows, func(item any) bool { return obj(item)["id"] == id })
		action := str(m, "action")
		var item M
		if idx >= 0 {
			item = obj(rows[idx])
		} else if action == "save" && id == "" {
			if len(rows) >= 48 {
				return nil, errors.New("每个模型至多保存 48 组设置")
			}
			id = randomID()
			item = M{"id": id}
			rows = append(rows, item)
		} else if action != "unpin" {
			return nil, errors.New("未找到这组运行设置")
		}
		switch action {
		case "remove":
			rows = slices.Delete(rows, idx, idx+1)
			if active["profile_id"] == id {
				delete(all, model)
				active = M{}
			}
		case "rename", "save":
			name := strings.TrimSpace(str(m, "name"))
			if name == "" || utf8.RuneCountInString(name) > 72 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
				return nil, errors.New("请输入 1 到 72 个字符作为设置名称")
			}
			for _, entry := range rows {
				if obj(entry)["id"] != id && strings.EqualFold(name, str(obj(entry), "name")) {
					return nil, errors.New("此模型已有同名运行设置")
				}
			}
			item["name"] = name
			if action == "save" {
				options := launchTuning(obj(m["settings"]))
				if len(options) == 0 || len(encode(options)) > 1<<20 {
					return nil, errors.New("请检查运行参数")
				}
				if e := validateNumbers(options); e != nil {
					return nil, e
				}
				item["settings"] = options
				if active["profile_id"] == id || m["always"] == true {
					active = maps.Clone(options)
					active["profile_id"] = id
					active["always_use"] = true
					all[model] = active
				}
			}
		case "pin":
			active = maps.Clone(obj(item["settings"]))
			active["profile_id"], active["always_use"] = id, true
			all[model] = active
		case "unpin":
			delete(active, "profile_id")
			active["always_use"] = false
			all[model] = active
		default:
			return nil, noAccess
		}
		registry["profiles"] = rows
		registry["version"] = randomID()
		if e = profileWrite(tx, key, registry); e != nil {
			return nil, e
		}
		if e = profileWrite(tx, overrides, all); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
	}
	return M{
		"profiles": rows,
		"version":  str(registry, "version"),
		"always":   str(active, "profile_id"),
		"pinned":   active["always_use"] == true,
	}, nil
}

func (s *Service) rememberLaunch(model string, tuning M) {
	if model == "" || len(model) > 8192 || len(encode(tuning)) > 1<<20 {
		return
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	all := obj(s.get(overrides, nil))
	active := obj(all[model])
	if active["always_use"] == true || len(active) > 0 && active["always_use"] == nil {
		return
	}
	tuning["always_use"] = false
	all[model] = tuning
	if e := s.set(overrides, all); e != nil {
		s.log("保存最近的模型参数失败 " + e.Error())
	}
}
