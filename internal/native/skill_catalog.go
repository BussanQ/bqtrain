package native

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Built-ins are ordinary, read-only instruction cards. They confer no tool,
// filesystem, connector, or network authority.
var stockSkills = []M{
	{
		"name":         "dataset-review",
		"description":  "检查训练样本的格式、一致性和重复问题",
		"instructions": "检查所给样本的字段与类型、空值、标签分布、重复和潜在信息泄漏。逐项列出证据与能实施的修复，并注明样本范围。",
	},
	{
		"name":         "training-notes",
		"description":  "整理实验参数、指标变化与下一轮建议",
		"instructions": "根据提供的训练记录提取基座、数据版本、有效批量、学习率和训练步数。注明缺失信息，解释指标变化并提出一次只改变一个变量的后续实验。",
	},
	{
		"name":         "explain-log",
		"description":  "按时间顺序排查日志中的首个错误",
		"instructions": "从提供的日志中找出最早出现的实际错误，区分根因与后续报错。给出验证办法。避免复述日志中的令牌与个人信息。",
	},
}

func settingMap(db reader, key string) M {
	v, _ := one(db, "SELECT value_json FROM app_settings WHERE key=?", key)
	return obj(v["value"])
}

func skillStamp(doc M) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(encode([]any{doc["source"], doc["path"], doc["markdown"]}))))
}

func (s *Service) skillSources(r *http.Request, m M) (any, error) {
	if s.member != nil {
		return nil, noAccess
	}
	switch r.Method {
	case "GET":
	case "PUT":
		settings := M{"agents": m["agents"] == true, "claude": m["claude"] == true}
		if e := s.set("bq_skill_sources", settings); e != nil {
			return nil, e
		}
	default:
		return nil, pass
	}
	return s.get("bq_skill_sources", M{}), nil
}

func (s *Service) skillIndex(db reader, projectID, only string) ([]M, error) {
	rows := []M{}
	seen := map[string]string{}
	enabled := settingMap(db, "bq_skills")
	project := M{}
	if projectID != "" {
		var err error
		project, err = one(db, projectColumns+" WHERE p.id=? AND p.archived=0", projectID)
		if err != nil {
			return nil, err
		}
	}
	choices := obj(project["skillChoices"])
	add := func(doc M, source string, linked bool) {
		name := str(doc, "name")
		if only != "" && name != only || len(rows) >= 2048 {
			return
		}
		doc["source"], doc["linked"] = source, linked
		if previous := seen[name]; previous != "" {
			doc["shadowed"], doc["shadowed_by"] = true, previous
		} else if doc["valid"] != false {
			seen[name] = source
		}
		active := enabled[name] != false
		if v, ok := choices[name].(bool); ok {
			active = v
			doc["overridden"] = true
		}
		doc["enabled"] = active && doc["valid"] != false && doc["shadowed"] != true
		if only == "" {
			delete(doc, "instructions")
			delete(doc, "markdown")
		} else {
			doc["digest"] = skillStamp(doc)
		}
		rows = append(rows, doc)
	}
	// Project folder contents are only discoverable after that folder has been
	// explicitly linked and folder skills enabled. Listing reads file metadata.
	if s.member == nil && num(project, "folderSkills") == 1 && str(project, "workingFolder") != "" {
		if root, e := s.projectDir(project); e == nil {
			entries := projectSkillItems(root, nil)
			for _, v := range entries {
				if !skillName.MatchString(v.Name) || only != "" && v.Name != only {
					continue
				}
				item := M{"name": v.Name, "description": v.Path, "valid": true, "path": join(root.Name(), v.Path)}
				if only != "" {
					f, e := openWorkspaceFile(root, v.Path)
					if e != nil {
						continue
					}
					raw, e := mediaRead(f, projectContextLimit)
					f.Close()
					if e != nil {
						continue
					}
					if doc, e := parseSkill(v.Name, raw); e == nil {
						doc["path"] = item["path"]
						item = doc
					} else {
						item["instructions"], item["markdown"] = string(raw), string(raw)
					}
				}
				add(item, "project", true)
			}
			root.Close()
		}
	}
	scan := func(root *os.Root, source string, external bool) {
		defer root.Close()
		entries, e := fs.ReadDir(root.FS(), ".")
		if e != nil {
			return
		}
		for _, d := range entries {
			if !skillName.MatchString(d.Name()) || only != "" && only != d.Name() || !d.IsDir() || len(rows) >= 2048 {
				continue
			}
			doc, e := readSkill(root, d.Name())
			if e != nil {
				if os.IsNotExist(e) {
					continue
				}
				doc = M{"valid": false, "name": d.Name(), "error": "无法解析 SKILL.md"}
			}
			add(doc, source, external)
		}
	}
	if root, e := s.openDataFolder("skills", false); e == nil {
		scan(root, "workspace", false)
	}
	if s.member == nil {
		prefs := settingMap(db, "bq_skill_sources")
		home, _ := os.UserHomeDir()
		if filepath.IsAbs(home) {
			for _, provider := range []string{"agents", "claude"} {
				if prefs[provider] != true {
					continue
				}
				path := join(home, "."+provider, "skills")
				info, e := os.Lstat(path)
				if e != nil || !info.IsDir() {
					continue
				}
				if root, e := os.OpenRoot(path); e == nil {
					scan(root, provider, true)
				}
			}
		}
	}
	for _, card := range stockSkills {
		name := str(card, "name")
		if doc, e := parseSkill(name, skillMarkdown(name, card)); e == nil {
			add(doc, "bundled", false)
		}
	}
	return rows, nil
}

func (s *Service) activeSkill(db reader, project, name string) (M, error) {
	if !skillName.MatchString(name) {
		return nil, noAccess
	}
	items, e := s.skillIndex(db, project, name)
	if e != nil {
		return nil, e
	}
	for _, doc := range items {
		if doc["enabled"] == true {
			return doc, nil
		}
	}
	return nil, fmt.Errorf("技能未启用或不存在：%s", name)
}

func (s *Service) skillSettings(db reader, project, name string, m M) (M, error) {
	enabled, ok := m["enabled"].(bool)
	if !ok && m["enabled"] != nil {
		return nil, noAccess
	}
	docs, e := s.skillIndex(db, project, "")
	if e != nil {
		return nil, e
	}
	flags := settingMap(db, "bq_skills")
	if project != "" {
		p, e := one(db, projectColumns+" WHERE p.id=?", project)
		if e != nil {
			return nil, e
		}
		flags = obj(p["skillChoices"])
	}
	for _, doc := range docs {
		id := str(doc, "name")
		if name != "" && id != name {
			continue
		}
		if !ok {
			delete(flags, id)
		} else {
			flags[id] = enabled
		}
	}
	if project != "" {
		_, err := s.db.Exec(
			"UPDATE chat_projects SET skill_choices=?,updated_at=? WHERE id=?",
			encode(flags),
			now(),
			project,
		)
		return flags, err
	}
	return flags, s.set("bq_skills", flags)
}

func skillMentions(text string) []string {
	names := []string{}
	for i, token := range strings.Fields(text) {
		if !strings.HasPrefix(token, "@") && !(i == 0 && strings.HasPrefix(token, "/")) {
			continue
		}
		id := strings.TrimRight(token[1:], ",.，。:：;；!?！？")
		if skillName.MatchString(id) && !slices.Contains(names, id) {
			names = append(names, id)
		}
		if len(names) >= 12 {
			break
		}
	}
	return names
}

func (s *Service) taskSkills(db reader, t M) (string, string, error) {
	if t["skills"] == nil {
		return "", "", nil
	}
	project, err := projectToolScope(db, taskToolRequest(t))
	if err != nil {
		return "", "", err
	}
	names := []string{}
	if t["skills"] == "*" {
		docs, e := s.skillIndex(db, project, "")
		if e != nil {
			return "", "", e
		}
		for _, doc := range docs {
			if doc["enabled"] == true {
				names = append(names, str(doc, "name"))
			}
		}
		slices.Sort(names)
	} else {
		for _, v := range list(t["skills"]) {
			name, _ := v.(string)
			names = append(names, name)
		}
	}
	if len(names) == 0 || len(names) > 64 {
		return "", "", errors.New("请指定 1 到 64 个启用的技能")
	}
	var out strings.Builder
	stamp := sha256.New()
	for _, name := range names {
		skill, e := s.activeSkill(db, project, name)
		if e != nil {
			return "", "", e
		}
		body := str(skill, "instructions")
		if body == "" || out.Len()+len(body) > 64<<10 {
			return "", "", errors.New("任务技能为空或超过 64 KiB")
		}
		fmt.Fprintln(stamp, name, skillStamp(skill))
		fmt.Fprintf(&out, "\n\n@%s\n%s", name, body)
	}
	return strings.TrimSpace(out.String()), fmt.Sprintf("%x", stamp.Sum(nil)), nil
}
