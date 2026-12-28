package native

import (
	"maps"
	"slices"
	"strings"
	"time"
)

type chatMemoryPlan struct {
	Text       string `json:"-"`
	State      string `json:"state"`
	Mode       string `json:"mode"`
	Entries    []M    `json:"entries"`
	Omitted    int    `json:"omitted"`
	SavedHere  int    `json:"saved_here"`
	Restricted bool   `json:"local_only"`
}

func replyReserve(request M, window int) int {
	reserve := max(0, num(request, "max_tokens"))
	if reserve == 0 && window > 0 {
		reserve = min(window/4, 2048)
	}
	return reserve
}
func memoryBudget(request M, window int, skills string) int {
	if window <= 0 {
		return -1
	}
	budget := window - replyReserve(request, window) - roughTokens(skills)
	for _, item := range list(request["messages"]) {
		budget -= contextMessageSize(obj(item))
	}
	return max(0, budget)
}

// Always resolve persisted thread settings and project membership on the Go
// side. Draft previews can further narrow the scope but cannot override a
// saved restriction. Missing or detached scopes fail closed.
func (s *Service) chatMemory(thread, project string, external, temporary, disabled bool, budget int) chatMemoryPlan {
	plan := chatMemoryPlan{State: "empty", Mode: "default", Entries: []M{}}
	if temporary {
		plan.State = "temporary"
		return plan
	}
	if thread != "" {
		var paused bool
		err := s.db.QueryRow(`SELECT COALESCE(t.project_id,''),COALESCE(json_extract(t.settings_json,'$.memoryDisabled'),0),
    CASE WHEN COALESCE(t.project_id,'')='' THEN 'default' ELSE COALESCE(p.memory_mode,'off') END
    FROM chat_threads t LEFT JOIN chat_projects p ON p.id=t.project_id WHERE t.id=?`, thread).
			Scan(&project, &paused, &plan.Mode)
		if err != nil {
			plan.State = "unavailable"
			return plan
		}
		disabled = disabled || paused
	} else if project != "" {
		if err := s.db.QueryRow("SELECT memory_mode FROM chat_projects WHERE id=?", project).Scan(&plan.Mode); err != nil {
			plan.State = "unavailable"
			return plan
		}
	}
	lines := []string{}
	if obj(s.get("bq_current-date-prompt", nil))["enabled"] == true {
		date := "当前日期 " + time.Now().Format("2006-01-02")
		lines = append(lines, date)
		if budget >= 0 {
			budget = max(0, budget-roughTokens(date)-1)
		}
	}
	plan.Text = strings.Join(lines, "\n")
	if disabled {
		plan.State = "paused"
		return plan
	}
	if plan.Mode != "default" && plan.Mode != "project_only" {
		plan.State = "off"
		return plan
	}
	enabled := false
	include := func(kind, scope, key, value, text string, here bool) {
		if strings.TrimSpace(value) == "" {
			return
		}
		tokens := roughTokens(text) + 1
		omitted := budget >= 0 && budget < tokens
		if omitted {
			plan.Omitted++
		} else {
			lines = append(lines, text)
			if budget >= 0 {
				budget -= tokens
			}
		}
		if here {
			plan.SavedHere++
		}
		plan.Entries = append(
			plan.Entries,
			M{"kind": kind, "scope": scope, "key": key, "value": value, "saved_here": here, "omitted": omitted},
		)
	}
	learned := func(id, scope string) {
		cfg := obj(s.get("bq_learned-memory:"+id, nil))
		if cfg["enabled"] != true {
			return
		}
		enabled = true
		entries := obj(cfg["entries"])
		if external && cfg["share_external"] != true {
			plan.Restricted = plan.Restricted || len(entries) > 0
			return
		}
		origins := obj(cfg["origins"])
		keys := slices.Sorted(maps.Keys(entries))
		for _, key := range keys {
			value := str(entries, key)
			include("fact", scope, key, value, "用户保存的上下文\n"+encode(M{key: value}), thread != "" && origins[key] == thread)
		}
	}
	if project != "" {
		learned(project, "project")
	}
	if plan.Mode == "default" {
		profile := obj(s.get("bq_profile", nil))
		if nickname := str(profile, "nickname"); nickname != "" {
			enabled = true
			if !external || profile["share_nickname"] == true {
				include("nickname", "personal", "", nickname, "用户希望被称为 "+encode(nickname), false)
			} else {
				plan.Restricted = true
			}
		}
		cfg := obj(s.get("bq_chat-memory", nil))
		if cfg["enabled"] == true {
			enabled = true
			if !external || cfg["share_external"] == true {
				include("notes", "personal", "", str(cfg, "text"), str(cfg, "text"), false)
			} else {
				plan.Restricted = plan.Restricted || str(cfg, "text") != ""
			}
		}
		learned("", "personal")
	}
	plan.Text = strings.Join(lines, "\n")
	if !enabled {
		plan.State = "disabled"
	} else if len(plan.Entries) > 0 {
		plan.State = "ready"
	}
	return plan
}

func (s *Service) chatInstructions(thread string, external bool) string {
	return s.chatMemory(thread, "", external, false, false, -1).Text
}

// This explicitly configured account instruction is independent of memory.
// API keys, worker jobs and editing helpers never pick it up implicitly.
func (s *Service) globalChatPrompt(external bool) string {
	cfg := obj(s.get("bq_chat-system", nil))
	if cfg["enabled"] != true || external && cfg["share_external"] != true {
		return ""
	}
	return strings.TrimSpace(str(cfg, "text"))
}
