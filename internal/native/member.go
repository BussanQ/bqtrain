package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

type memberPolicy struct {
	host  *Service
	local *Service
	id    string
}

func (s *Service) BindMember(host *Service, id string) {
	s.compute = host.compute
	s.member = &memberPolicy{host: host, id: id, local: s}
}

func (s *Service) MemberEnabled(id string) bool {
	var active bool
	return s.db.QueryRow("SELECT active FROM bq_api_members WHERE id=?", id).Scan(&active) == nil && active
}

func (s *Service) MemberWorkspaceEnabled(id string) bool {
	var ok bool
	return s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_api_members m JOIN bq_logins l ON l.member=m.id WHERE m.id=? AND m.active=1 AND l.verifier IS NOT NULL)", id).
		Scan(&ok) ==
		nil &&
		ok
}
func (s *Service) MemberWorkspaces() ([]string, error) {
	result := []string{}
	rows, err := s.db.Query(
		"SELECT m.id FROM bq_api_members m JOIN bq_logins l ON l.member=m.id WHERE m.active=1 AND l.verifier IS NOT NULL ORDER BY m.id",
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}
func (s *Service) HasMember(id string) (bool, error) {
	var present bool
	e := s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_api_members WHERE id=?)", id).Scan(&present)
	return present, e
}

func (m *memberPolicy) grant() (apiGrant, error) {
	var raw string
	var g apiGrant
	if m.host.db.QueryRow("SELECT models FROM bq_api_members WHERE id=? AND active=1", m.id).Scan(&raw) != nil ||
		json.Unmarshal([]byte(raw), &g.member) != nil ||
		g.member == nil {
		return g, noAccess
	}
	return g, nil
}

func (m *memberPolicy) models(status bool) (M, error) {
	g, e := m.grant()
	if e != nil {
		return nil, e
	}
	host := m.host
	data := []M{}
	ids := []string{}
	variants := []any{}
	out := M{"loading": false}
	for _, instance := range []*Service{m.local, host} {
		if instance == nil {
			continue
		}
		instance.mu.Lock()
		if instance == m.local {
			out["loading"] = instance.loading != nil
		}
		for _, srv := range instance.models {
			id := srv.publicID()
			if srv.stopping || !g.allowsModel(id, srv.repo) {
				continue
			}
			row := srv.row()
			row["id"], row["display_name"], row["primary"], row["quant"] = id, id, len(data) == 0, ""
			row["capabilities"] = M{"vision": false, "tools": false}
			if instance == m.local {
				row["owned"] = true
			}
			delete(row, "pid")
			if len(data) == 0 {
				out["active_model"], out["model_identifier"], out["context_length"], out["engine"], out["is_gguf"] = id, id, srv.ctx, srv.engine, row["is_gguf"]
			}
			data = append(data, row)
			ids = append(ids, id)
			variants = append(variants, nil)
		}
		instance.mu.Unlock()
	}
	if status {
		out["serving"], out["serving_checkpoints"], out["serving_quants"], out["loaded"] = ids, ids, variants, len(
			data,
		) > 0
		return out, nil
	}
	return M{"object": "list", "data": data}, nil
}

// Account-local generation IDs must never be used to cancel a different
// account's request on the shared worker. The host lease pins the real model.
func (m *memberPolicy) borrow(id string, cancel context.CancelFunc) (*server, func(), error) {
	g, e := m.grant()
	if e != nil {
		return nil, nil, noAccess
	}
	if m.local != nil {
		if srv, release, err := m.borrowFrom(m.local, id, g, cancel); srv != nil || errors.Is(err, noAccess) {
			return srv, release, err
		}
	}
	return m.borrowFrom(m.host, id, g, cancel)
}
func (m *memberPolicy) borrowFrom(h *Service, id string, g apiGrant, cancel context.CancelFunc) (*server, func(), error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, srv := range h.models {
		if srv.stopping || id != srv.publicID() || h.closing || !g.allowsModel(id, srv.repo) {
			continue
		}
		if h.inUse(srv) >= 16 {
			return nil, nil, errors.New("推理请求过多，请稍后再试")
		}
		lease := "member-" + randomID()
		h.active[lease] = &generation{srv: srv, cancel: cancel}
		local := *srv
		local.id, local.file, local.name, local.q = id, id, id, ""
		local.tools, local.vision = false, false
		return &local, func() { h.releaseGeneration(lease) }, nil
	}
	return nil, nil, errors.New("所选模型未加载或未授权")
}

func memberChatRequest(m M) error {
	if m["native_project_context"] != nil || m["enable_tools"] == true || m["native_tools"] == true ||
		m["mcp_enabled"] == true ||
		len(list(m["tools"])) > 0 {
		return noAccess
	}
	// Only pass the supported text generation fields to the shared process.
	safe := M{}
	for _, k := range []string{"model", "messages", "max_tokens", "temperature", "top_p", "stream", "stop", "presence_penalty", "frequency_penalty", "seed", "response_format"} {
		if v := m[k]; v != nil {
			safe[k] = v
		}
	}
	if str(m, "provider_id") != "" {
		safe["model"] = str(m, "external_model")
	}
	if !validCompletion(safe) {
		return errors.New("共享模型仅支持文本对话，请检查输入与采样参数")
	}
	for _, k := range []string{"top_k", "min_p", "repetition_penalty"} {
		if x, ok := m[k].(float64); ok {
			safe[k] = x
		}
	}
	if v, ok := m["enable_thinking"].(bool); ok {
		safe["enable_thinking"] = v
	}
	for _, k := range []string{"provider_id", "provider_type", "external_model", "provider_version"} {
		if v, ok := m[k].(string); ok {
			safe[k] = v
		}
	}
	clear(m)
	for k, v := range safe {
		m[k] = v
	}
	return nil
}

func memberRoute(p, method string) bool {
	switch p {
	case "health",
		"system",
		"system/hardware",
		"system/live",
		"train/status",
		"train/diffusion/status",
		"train/runs",
		"train/diffusion/runs",
		"scheduled-tasks/native-resources":
		return method == "GET"
	case "inference/chat/completions",
		"inference/chat/count_tokens",
		"inference/cancel",
		"inference/active-generations",
		"chat/context",
		"chat/project-attachments",
		"chat/project-folders",
		"chat/compose",
		"chat/translation",
		"chat/detect-language",
		"chat/bookmarks",
		"chat/settings",
		"chat/messages:batch",
		"chat/attachment-originals",
		"chat/import-files",
		"settings/about",
		"settings/shortcuts",
		"settings/training-charts",
		"chat/export",
		"chat-export/pdf",
		"chat/project-folder-access",
		"chat/agents-md",
		"datasets/upload",
		"rag/ocr",
		"rag/extract-text",
		"settings/chat-memory",
		"settings/chat-system",
		"settings/current-date-prompt",
		"settings/learned-memory",
		"settings/upload-limit",
		"settings/translate-history",
		"settings/tool-result-limit":
		return true
	}
	if strings.HasPrefix(p, "chat/projects/") {
		_, action, _ := strings.Cut(strings.TrimPrefix(p, "chat/projects/"), "/")
		return action == "placement" || action == "" || action == "memory" || action == "files" ||
			strings.HasPrefix(action, "files/")
	}
	for _, prefix := range []string{"inference/chat-runs", "chat/threads", "chat/attachments", "prompts", "characters", "settings/appearance", "settings/profile", "settings/translate-history", "providers", "scheduled-tasks", "chat/projects", "train/runs", "train/diffusion/runs"} {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

func (s *Service) MemberRequest(w http.ResponseWriter, r *http.Request, a Identity) {
	if s.member == nil || s.member.id != a.ID || !s.owner() {
		fail(w, 403, noAccess)
		return
	}
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	if p == "auth/member-keys" || strings.HasPrefix(p, "auth/member-keys/") {
		m := M{}
		if r.Method == "POST" || r.Method == "PATCH" {
			r.Body = http.MaxBytesReader(w, r.Body, 65536)
			if json.NewDecoder(r.Body).Decode(&m) != nil || m == nil {
				fail(w, 400, noAccess)
				return
			}
		}
		result, err := s.member.host.scopedKeys(r, strings.Replace(p, "member-keys", "api-keys", 1), m, a.ID)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if r.Method == "GET" {
			if models, e := s.member.models(true); e == nil {
				obj(result)["models"] = models["serving"]
			}
		}
		respond(w, 200, result)
		return
	}
	if strings.HasPrefix(p, "/v1/") {
		s.member.host.serveAPI(w, r, apiGrant{member: a.Models, account: a.ID})
		return
	}
	if r.Method == "GET" {
		switch p {
		case "inference/models", "inference/loaded-models", "inference/status":
			v, e := s.member.models(p == "inference/status")
			if e != nil {
				fail(w, 403, e)
			} else {
				respond(w, 200, v)
			}
			return
		case "mcp/servers/", "rag/knowledge-bases":
			// No host connectors or knowledge scopes cross account boundaries.
			respond(w, 200, []M{})
			return
		}
	}
	if !memberRoute(p, r.Method) && !memberWorkspaceRoute(p, r.Method) {
		fail(w, 403, noAccess)
		return
	}
	if !s.Handle(w, r) {
		http.NotFound(w, r)
	}
}

func allowedMemberProvider(p M) bool {
	return slices.ContainsFunc(providerPresets, func(v struct{ kind, name, base string }) bool {
		return strings.HasPrefix(v.base, "https://") && v.kind == p["provider_type"] &&
			v.base == strings.TrimSuffix(str(p, "base_url"), "/")
	}) && len(obj(p["extra_headers"])) == 0
}

type limitedRemoteKey struct{}

// The password still identifies the owner. A remote session without the
// separate host control permission can chat, but cannot drive any tools.
func (s *Service) RestrictedRequest(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	if p == "inference/models" || p == "inference/loaded-models" || p == "inference/status" {
		if r.Method != "GET" {
			fail(w, 403, noAccess)
			return
		}
		r.URL.Path = "/api/inference/loaded-models"
		if p == "inference/status" {
			r.URL.Path = "/api/inference/status"
		}
	} else if !memberRoute(p, r.Method) || strings.HasPrefix(p, "providers/") && r.Method != "GET" || strings.HasPrefix(p, "scheduled-tasks") && r.Method != "GET" || (strings.HasPrefix(p, "chat/projects/") || p == "chat/projects" && r.Method != "GET") || strings.HasPrefix(p, "train/") && r.Method != "GET" || p == "datasets/upload" {
		if r.Method == "GET" && (p == "rag/knowledge-bases" || p == "mcp/servers/") {
			respond(w, 200, []M{})
			return
		}
		fail(w, 403, noAccess)
		return
	}
	if !s.Handle(w, r.WithContext(context.WithValue(r.Context(), limitedRemoteKey{}, true))) {
		http.NotFound(w, r)
	}
}
