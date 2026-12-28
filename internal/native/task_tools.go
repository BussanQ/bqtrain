package native

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"strings"
)

func taskToolRequest(t M) M {
	return M{
		"thread_id":                  t["threadId"],
		"project_id":                 t["projectId"],
		"enabled_tools":              t["tools"],
		"mcp_enabled":                len(list(t["mcpServerIds"])) > 0,
		"mcp_server_ids":             t["mcpServerIds"],
		"max_tool_calls_per_message": t["maxToolCalls"],
		"rag_scope":                  M{"kb_id": t["knowledgeId"]},
	}
}
func usesAgent(t M) bool {
	if t["nativeTools"] == true || str(t, "knowledgeId") != "" {
		return true
	}
	for _, v := range list(t["mcpServerIds"]) {
		if id, _ := v.(string); strings.HasPrefix(id, "bqm-") {
			return true
		}
	}
	for _, v := range list(t["tools"]) {
		if v == "search_knowledge_base" {
			return true
		}
	}
	return false
}

var grantNeeded = errors.New("后台工具尚未授权或配置已变化，请编辑任务并明确授权")

func needsTaskTools(t M) bool {
	return len(list(t["tools"])) > 0 || len(list(t["mcpServerIds"])) > 0 || str(t, "knowledgeId") != ""
}

func (s *Service) taskFingerprint(db reader, t M, instructions *string) (string, error) {
	if t["nativeTools"] != true || t["access"] != "sandboxed" || t["sandboxLevel"] != "high" ||
		t["legacyContext"] == true {
		return "", errors.New("本机工具任务仅允许严格沙盒，不支持旧版上下文")
	}
	if str(t, "model") == "" {
		return "", errors.New("后台工具需要指定模型")
	}
	data := M{}
	if t["skills"] != nil {
		body, digest, e := s.taskSkills(db, t)
		if e != nil {
			return "", e
		}
		data["skills"], data["skillHash"] = t["skills"], digest
		if instructions != nil {
			*instructions = body
		}
	}
	var tools map[string]toolSpec
	if needsTaskTools(t) || t["skills"] == nil {
		var e error
		tools, e = desktopTools(db, taskToolRequest(t), true)
		if e != nil {
			return "", e
		}
	}
	for _, key := range strings.Fields("id prompt model threadId projectId knowledgeId tools mcpServerIds maxToolCalls maxRunMinutes schedule timezone") {
		data[key] = t[key]
	}
	if id, _ := externalTarget(str(t, "model")); id != "" {
		p, e := providerByID(db, id)
		if e != nil || p["native"] != true || p["is_enabled"] != true ||
			needsTaskTools(t) &&
				(p["api_type"] != "chat_completions" && p["api_type"] != "responses" || p["remote_tools_only"] == true) {
			return "", unsupportedTools
		}
		data["provider"] = []any{p["base_url"], p["updated_at"]}
	}
	for alias, t := range tools {
		data[alias] = t.revision
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(encode(data)))), nil
}
func (s *Service) taskPermission(db reader, t M) error {
	stamp, e := s.taskFingerprint(db, t, nil)
	if e != nil {
		return e
	}
	if stamp != str(t, "toolGrant") {
		return grantNeeded
	}
	return nil
}
func (s *Service) validTaskGrant(t M) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if rid := str(t, "activeRunID"); rid != "" {
		if _, e = one(tx, "SELECT id FROM scheduled_task_runs WHERE id=? AND task_id=? AND status='running'", rid, t["id"]); e != nil {
			return grantNeeded
		}
	}
	current, e := taskRows(tx, "WHERE owner_subject='bqtrain' AND bq_owned=1 AND id=?", t["id"])
	if e != nil || len(current) != 1 || current[0]["toolGrant"] != t["toolGrant"] {
		return grantNeeded
	}
	return s.taskPermission(tx, current[0])
}
func (s *Service) applyGrant(db reader, t, changes M) error {
	if _, ok := changes["toolGrant"]; ok {
		return noAccess
	}
	flag, ok := changes["authorizeTools"]
	delete(changes, "authorizeTools")
	if t["nativeTools"] == true && changes["nativeTools"] == false {
		// Disabling is a revocation, never a transfer of web_search, MCP
		// or other execution rights to a different task type.
		changes["toolGrant"], changes["knowledgeId"] = "", ""
		changes["tools"], changes["mcpServerIds"] = []any{}, []any{}
		changes["skills"], changes["access"], changes["sandboxLevel"] = nil, "sandboxed", "high"
		return nil
	}
	_, changingSkills := changes["skills"]
	if t["nativeTools"] == true && !ok &&
		(changingSkills || changes["tools"] != nil || changes["mcpServerIds"] != nil || changes["knowledgeId"] != nil) {
		// Older editors omitted the mode and consent fields on a full save.
		changes["toolGrant"] = ""
	}
	draft := maps.Clone(t)
	maps.Copy(draft, changes)
	if draft["nativeTools"] == true {
		// A prior editor could mix foreign IDs into a native task. Refuse
		// to grant such a selection, but never block revocation on it.
		if id := str(draft, "knowledgeId"); id != "" && !strings.HasPrefix(id, "bqk-") {
			if flag == true {
				return noAccess
			}
			changes["knowledgeId"], changes["toolGrant"] = "", ""
		}
		local := []any{}
		ids := list(draft["mcpServerIds"])
		for _, v := range ids {
			if id, ok := v.(string); !ok || strings.HasPrefix(id, "bqm-") {
				local = append(local, v)
			}
		}
		if len(local) != len(ids) {
			if flag == true {
				return noAccess
			}
			changes["mcpServerIds"], changes["toolGrant"] = local, ""
		}
	}
	if !usesAgent(draft) {
		changes["toolGrant"] = ""
		return nil
	}
	if ok {
		changes["toolGrant"] = ""
		if flag == true {
			stamp, e := s.taskFingerprint(db, draft, nil)
			if e != nil {
				return e
			}
			changes["toolGrant"] = stamp
		}
	}
	return nil
}

func (s *Service) cancelTask(id string) {
	s.agent.Lock()
	defer s.agent.Unlock()
	if cancel := s.agent.tasks[id]; cancel != nil {
		cancel()
	}
}
