package native

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// A saved sampler can follow a model across conversations. Keep it separate
// from thread permissions, selected tools, memory and private data sources.
func validateSample(value any) error {
	sample, ok := value.(M)
	if !ok || len(sample) == 0 || len(encode(sample)) > 256<<10 {
		return errors.New("推理预设无效或过大")
	}
	ranges := map[string][2]float64{
		"temperature": {0, 2}, "topP": {0, 1}, "topK": {-1, 100}, "minP": {0, 1},
		"presencePenalty": {0, 2}, "repetitionPenalty": {1, 2}, "maxTokens": {0, 9007199254740991},
		"compactPercent": {40, 98}, "seed": {-9007199254740991, 9007199254740991},
	}
	for k, v := range sample {
		valid := false
		switch k {
		case "systemPrompt", "stop":
			_, valid = v.(string)
		case "reasoningEnabled", "json", "autoCompact":
			_, valid = v.(bool)
		case "reasoningEffort":
			valid = slices.Contains([]string{"minimal", "low", "medium", "high", "xhigh", "max"}, str(sample, k))
		default:
			if bounds, known := ranges[k]; known {
				n, number := v.(float64)
				valid = number && n >= bounds[0] && n <= bounds[1]
				switch k {
				case "seed", "maxTokens", "topK", "compactPercent":
					valid = valid && math.Trunc(n) == n || k == "seed" && v == nil
				}
			}
		}
		if !valid {
			return fmt.Errorf("不支持的推理预设参数或数值 %q", k)
		}
	}
	return nil
}

func validSettingName(k string) bool {
	return strings.TrimSpace(k) != "" && k != "__proto__" && k != "constructor" && k != "prototype"
}

func editPresets(current, patch any) ([]any, error) {
	changes, ok := patch.(M)
	if !ok || len(changes) == 0 {
		return nil, errors.New("没有预设更改")
	}
	next := slices.Clone(list(current))
	if next == nil {
		next = []any{}
	}
	for name, edit := range changes {
		if !validSettingName(name) || utf8.RuneCountInString(name) > 120 {
			return nil, errors.New("请输入 1 到 120 个字符的预设名称")
		}
		next = slices.DeleteFunc(next, func(item any) bool { return obj(item)["name"] == name })
		if edit != nil {
			item := obj(edit)
			if item["name"] != name {
				return nil, errors.New("预设名称不匹配")
			}
			if err := validateSample(item["params"]); err != nil {
				return nil, err
			}
			next = append(next, M{"name": name, "params": item["params"]})
		}
	}
	if len(next) > 512 || len(encode(next)) > 4<<20 {
		return nil, errors.New("预设过多，请先删除不用的预设")
	}
	return next, nil
}

func updateSamples(current, patch any) (M, error) {
	changes, ok := patch.(M)
	if !ok {
		return nil, errors.New("按模型保存的参数无效")
	}
	next := obj(current)
	for key, value := range changes {
		if !validSettingName(key) || len(key) > 8192 {
			return nil, errors.New("模型名称无效")
		}
		if value == nil {
			delete(next, key)
			continue
		}
		if err := validateSample(value); err != nil {
			return nil, err
		}
		next[key] = value
	}
	if len(next) > 2048 || len(encode(next)) > 8<<20 {
		return nil, errors.New("已存的模型参数过多，请先清理")
	}
	return next, nil
}

func savedChatSettings(db reader) (M, error) {
	entries, err := rows(db, "SELECT key,value_json FROM chat_settings")
	if err != nil {
		return nil, err
	}
	saved := M{}
	for _, e := range entries {
		saved[str(e, "key")] = e["value"]
	}
	// Versions that stored an edit request as a regular setting kept only
	// the most recent edit. Recover it when valid.
	if patch, ok := saved["editCustomPresets"]; ok {
		if updated, e := editPresets(saved["customPresets"], patch); e == nil {
			saved["customPresets"] = updated
		}
		delete(saved, "editCustomPresets")
	}
	return saved, nil
}

func setChatPreference(tx *sql.Tx, saved M, key string, value any) error {
	var err error
	if !validSettingName(key) || len(key) > 128 {
		return errors.New("设置名称无效")
	}
	switch key {
	case "editCustomPresets":
		key = "customPresets"
		value, err = editPresets(saved[key], value)
		if err == nil {
			_, err = tx.Exec("DELETE FROM chat_settings WHERE key='editCustomPresets'")
		}
	case "customPresets", "inferenceParamsByModel", "compactByModel":
		return errors.New("请按名称修改预设")
	case "editModelParams":
		key = "inferenceParamsByModel"
		value, err = updateSamples(saved[key], value)
	case "inferenceParams":
		err = validateSample(value)
	case "setupComplete",
		"confirmBeforeDeleting",
		"alwaysDeleteFiles",
		"autoTitleNewChats",
		"continueOnClose",
		"rememberParamsPerModel",
		"temporaryByDefault",
		"projectAttachments",
		"autoCompact",
		"askUserEnabled":
		if _, ok := value.(bool); !ok {
			return errors.New("开关必须为布尔值")
		}
	case "compactPercent":
		err = validateSample(M{key: value})
	}
	if err != nil {
		return err
	}
	_, err = tx.Exec(
		"INSERT OR REPLACE INTO chat_settings(key,value_json,updated_at) VALUES(?,?,datetime('now'))",
		key,
		encode(value),
	)
	if err == nil {
		saved[key] = value
	}
	return err
}

func (s *Service) chatSettings(r *http.Request, m M) (any, error) {
	switch r.Method {
	case http.MethodGet:
		data, err := savedChatSettings(s.db)
		return M{"settings": data}, err
	case http.MethodPut:
		tx, err := s.db.BeginTx(r.Context(), nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		saved, err := savedChatSettings(tx)
		if err != nil {
			return nil, err
		}
		for k, v := range m {
			if err = setChatPreference(tx, saved, k, v); err != nil {
				return nil, err
			}
		}
		if !s.owner() {
			return nil, noAccess
		}
		return M{"settings": saved}, tx.Commit()
	}
	return nil, pass
}

func chatDefaultsForModel(saved M, key, quant string) M {
	result := M{}
	for k, v := range obj(saved["inferenceParams"]) {
		result[k] = v
	}
	if saved["rememberParamsPerModel"] == true {
		samples := obj(saved["inferenceParamsByModel"])
		params := samples[key]
		if quant != "" {
			params = samples[key+"\x00"+quant]
		}
		for k, v := range obj(params) {
			result[k] = v
		}
	}
	return result
}

// The suggestion is computed once, at creation. It never calls a provider
// or revisits an existing thread that the user may already have renamed.
func (s *Service) initialChatTitle(m M) error {
	hint, ok := m["titleHint"].(string)
	delete(m, "titleHint")
	if !ok || hint == "" {
		return nil
	}
	var flag string
	if err := s.db.QueryRow("SELECT value_json FROM chat_settings WHERE key='autoTitleNewChats'").Scan(&flag); err != nil &&
		err != sql.ErrNoRows {
		return err
	}
	if flag == "false" {
		return nil
	}
	for _, line := range strings.Split(hint, "\n") {
		clean := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(line), "# >\t"))
		if clean == "" || strings.HasPrefix(clean, "```") || strings.HasPrefix(clean, "~~~") {
			continue
		}
		clean = strings.Join(strings.Fields(clean), " ")
		for i, r := range clean {
			if strings.ContainsRune("。！？!?；", r) && utf8.RuneCountInString(clean[:i]) >= 5 {
				clean = clean[:i+utf8.RuneLen(r)]
				break
			}
		}
		text := []rune(clean)
		m["title"] = string(text[:min(52, len(text))])
		break
	}
	return nil
}
