package native

import (
	"database/sql"
	"errors"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

const personSettingsKey = "bq_person_options"

var personDefaults = M{
	"defaultAssistant": "", "starters": true, "modelHint": true, "showAssistants": true,
	"shape": "square", "sort": "recent", "avatars": "circle", "timestamps": true,
	"suggestions": true, "trimIncomplete": false, "collapseBlank": false, "examples": true,
	"autoNarrate": false, "narration": "all", "scanDepth": 12, "budget": 1024,
	"replyOrder": "natural", "selfReplies": false, "view": "chat",
}

func personSettings(db reader) M {
	p := maps.Clone(personDefaults)
	maps.Copy(p, settingMap(db, personSettingsKey))
	if id := str(p, "defaultAssistant"); id != "" {
		if item, e := desktopItem(db, "characters", id); e != nil || item["assistant"] == nil {
			p["defaultAssistant"] = ""
		}
	}
	return p
}

func (s *Service) peopleSettings(r *http.Request, m M) (M, error) {
	if r.Method == "GET" {
		return personSettings(s.db), nil
	}
	if r.Method != "PUT" {
		return nil, pass
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	prefs := personSettings(s.db)
	enums := map[string][]string{
		"shape": {"portrait", "square"}, "sort": {"recent", "name", "created", "updated", "chats"},
		"avatars": {"circle", "portrait", "square", "hidden"}, "narration": {"all", "plain", "dialogue"},
		"replyOrder": {"natural", "list", "manual"}, "view": {"chat", "novel", "stage"},
	}
	for k, v := range m {
		switch k {
		case "defaultAssistant":
			id, ok := v.(string)
			if !ok {
				return nil, noAccess
			}
			if id != "" {
				item, e := desktopItem(s.db, "characters", id)
				if e != nil || item["assistant"] == nil {
					return nil, errors.New("请选择已保存的助手")
				}
			}
		case "budget", "scanDepth":
			n := num(m, k)
			if n < 0 || n > 32768 || k == "scanDepth" && n > 200 || v != float64(n) {
				return nil, errors.New("世界书参数超出范围")
			}
		default:
			if choices := enums[k]; len(choices) != 0 {
				if !slices.Contains(choices, str(m, k)) {
					return nil, noAccess
				}
			} else {
				_, choice := personDefaults[k].(bool)
				if _, ok := v.(bool); !choice || !ok {
					return nil, noAccess
				}
			}
		}
		prefs[k] = v
	}
	return prefs, s.set(personSettingsKey, prefs)
}

func sceneDefaults(tx *sql.Tx, m M) error {
	prefs := personSettings(tx)
	settings := M{"view": prefs["view"], "allowSelfReplies": prefs["selfReplies"], "replyOrder": prefs["replyOrder"]}
	maps.Copy(settings, obj(m["settings"]))
	m["settings"] = settings
	if _, set := m["personaId"]; !set {
		row, _ := one(tx, `SELECT id FROM bq_items WHERE kind='personas' AND json_extract(item,'$.isDefault')=1 LIMIT 1`)
		if row["id"] != nil {
			m["personaId"] = row["id"]
		}
	}
	return nil
}

func sceneUsername(tx *sql.Tx, m M) (string, error) {
	if id := str(m, "personaId"); id != "" {
		user, e := desktopItem(tx, "personas", id)
		if e != nil {
			return "", errors.New("所选身份已不存在")
		}
		return str(user, "name"), nil
	}
	if name := strings.TrimSpace(str(m, "userName")); name != "" {
		if len([]rune(name)) > 200 {
			return "", errors.New("身份名称过长")
		}
		return name, nil
	}
	return "User", nil
}

var greetingMacro = regexp.MustCompile(`(?i)\{\{\s*(?:user|char)\s*\}\}|<(?:user|char|bot)>`)

func greetingText(speaker M, who string, m M) (string, error) {
	opening := str(speaker, "firstMes")
	index := num(m, "greeting")
	if index > 0 {
		others := list(speaker["alternateGreetings"])
		if index > len(others) {
			return "", errors.New("开场白已变化")
		}
		opening, _ = others[index-1].(string)
	} else if index == -1 {
		return "", nil
	}
	return greetingMacro.ReplaceAllStringFunc(opening, func(key string) string {
		if strings.Contains(strings.ToLower(key), "user") {
			return who
		}
		return str(speaker, "name")
	}), nil
}

func assistantSettings(speaker M) M {
	a := obj(speaker["assistant"])
	if len(a) == 0 {
		return nil
	}
	p := portableFields(a, strings.Fields("temperature topP topK minP repetitionPenalty presencePenalty contextMessages"))
	for key, dest := range map[string]string{"codeTools": "codeToolsEnabled", "thinking": "reasoningEnabled", "mcpTools": "mcpEnabledForChat", "deepResearch": "deepResearchEnabled"} {
		if v, ok := a[key].(bool); ok {
			p[dest] = v
		}
	}
	if effort := str(a, "thinkingEffort"); effort != "" {
		p["reasoningEffort"] = effort
	}
	if a["webFetch"] != nil || a["webSearch"] != nil {
		p["webFetchToolsEnabled"] = a["webFetch"] == true || a["webSearch"] == true
	}
	if v := list(a["mcpServers"]); len(v) > 0 {
		p["mcpChatServerIds"] = v
	}
	if book := str(a, "knowledgeBaseId"); book != "" {
		p["ragEnabled"] = true
		p["ragSource"] = M{"type": "kb", "kbId": book}
	}
	if p["webFetchToolsEnabled"] == true || p["codeToolsEnabled"] == true || p["mcpEnabledForChat"] == true {
		p["toolsEnabled"] = true
		p["permissionMode"] = "ask"
	}
	return p
}
