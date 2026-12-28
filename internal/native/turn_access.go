package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

type loginContextKey struct{}
type personalTurnKey struct{}

// WithLoginLifetime is called only by the authenticated workbench. Request
// cancellation and logging out are different events for server-managed runs.
func WithLoginLifetime(r *http.Request, login context.Context) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), loginContextKey{}, login))
}

type turnPermit struct {
	mode, thread string
	srv          *server
	login        context.Context
	scope        [32]byte
	epoch        uint64
	expires      time.Time
}

func turnMode(ctx context.Context) string {
	grant, _ := ctx.Value(personalTurnKey{}).(turnPermit)
	return grant.mode
}

func (s *Service) turnLogin(ctx context.Context) context.Context {
	client := location(ctx)
	if client.Remote || ctx.Value(limitedRemoteKey{}) == true || s.member != nil || !s.owner() || !s.cfg.Tools ||
		ctx.Err() != nil {
		return nil
	}
	if client.Desktop {
		return s.ctx
	}
	login, _ := ctx.Value(loginContextKey{}).(context.Context)
	if login == nil || login.Done() == nil || login.Err() != nil {
		return nil
	}
	return login
}

func hostToolsAllowed() bool { return os.Getenv("BQTRAIN_HOST_TOOLS") == "1" }

func personalScope(req M) [32]byte {
	// Bind the exact messages and the selected tools. Never retain a prompt.
	scope := M{}
	for _, k := range strings.Fields("thread_id user_message_id session_id model enabled_tools mcp_enabled mcp_server_ids mcp_load_mode project_file_access trusted_folder rag_scope permission_mode max_tool_calls_per_message unlimited_tool_calls tool_call_timeout wait_for_tools sandbox_level skill_selection messages sandbox_attachments") {
		scope[k] = req[k]
	}
	return sha256.Sum256([]byte(encode(scope)))
}

func validPersonalRequest(req M) bool {
	thread := str(req, "thread_id")
	return workspaceBaseName(thread) && !strings.HasPrefix(thread, "temp-") && workspaceBaseName(str(req, "user_message_id")) &&
		str(req, "model") != "" && str(req, "session_id") != "" && req["stream"] == true && req["enable_tools"] == true &&
		req["sandbox_level"] == "high" && (req["permission_mode"] == "ask" || req["permission_mode"] == "auto") &&
		(len(list(req["enabled_tools"])) > 0 || req["mcp_enabled"] == true) &&
		!slices.Contains(list(req["enabled_tools"]), any("computer")) && req["computer_session"] == nil &&
		req["background_tool_calls"] != true && req["native_project_context"] == nil && req["provider_id"] == nil && req["external_model"] == nil &&
		!hasImageParts(req) && len(list(req["messages"])) > 0 && req["disable_sandbox"] == nil &&
		req["bypass_permissions"] == nil &&
		req["tools"] == nil
}

// GrantPersonalTurn is not a service route. The workbench supplies a native
// confirmation or local owner reauthentication, independent of chat JSON.
func (s *Service) GrantPersonalTurn(ctx context.Context, mode string, req M, confirm func() bool) (M, error) {
	login := s.turnLogin(ctx)
	if login == nil || confirm == nil || !validPersonalRequest(req) ||
		mode != "automatic" && mode != "software" && mode != "full" {
		return nil, noAccess
	}
	if mode != "automatic" {
		if !hostToolsAllowed() {
			return nil, errors.New("服务未开放主机命令，请在服务启动前设置 BQTRAIN_HOST_TOOLS=1")
		}
		if !slices.Contains(list(req["enabled_tools"]), any("terminal")) &&
			!slices.Contains(list(req["enabled_tools"]), any("python")) {
			return nil, noAccess
		}
	}
	h := &s.agent
	h.Lock()
	epoch := h.epoch
	h.Unlock()
	thread, model := str(req, "thread_id"), str(req, "model")
	if !scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	s.mu.Lock()
	srv := s.resident(model)
	s.mu.Unlock()
	if srv == nil || srv.external != nil || !srv.tools {
		return nil, unsupportedTools
	}
	scope := personalScope(req)
	if !confirm() || ctx.Err() != nil || login.Err() != nil || !s.owner() {
		return nil, errors.New("未能确认本轮权限，请重新授权")
	}
	s.mu.Lock()
	same := srv == s.resident(model)
	s.mu.Unlock()
	if !same {
		return nil, noAccess
	}
	h.Lock()
	defer h.Unlock()
	if epoch != h.epoch {
		return nil, noAccess
	}
	if h.permits == nil {
		h.permits = map[string]turnPermit{}
	}
	for token, v := range h.permits {
		if v.login.Err() != nil || !v.expires.After(time.Now()) || v.login.Done() == login.Done() && v.thread == thread {
			delete(h.permits, token)
		}
	}
	if len(h.permits) >= 32 {
		return nil, noAccess
	}
	token := "bqp-" + randomID()
	h.permits[token] = turnPermit{
		mode:    mode,
		thread:  thread,
		srv:     srv,
		login:   login,
		scope:   scope,
		epoch:   epoch,
		expires: time.Now().Add(time.Minute),
	}
	return M{"token": token}, nil
}

func (s *Service) consumePersonalTurn(ctx context.Context, token string, srv *server, req M) (turnPermit, error) {
	login := s.turnLogin(ctx)
	h := &s.agent
	h.Lock()
	grant, ok := h.permits[token]
	if ok {
		delete(h.permits, token)
	}
	current := h.epoch
	h.Unlock()
	if !ok || login == nil || grant.login.Done() != login.Done() || !grant.expires.After(time.Now()) || grant.srv != srv || current != grant.epoch ||
		!validPersonalRequest(req) ||
		personalScope(req) != grant.scope ||
		grant.mode != "automatic" && !hostToolsAllowed() {
		return turnPermit{}, errors.New("本轮权限无效或已过期，请重新确认模型、工具和对话")
	}
	return grant, nil
}

// Project and trusted-folder writes, questions, plans, explicit MCP prompts,
// and computer control always keep their separate confirmation boundary.
func turnApproval(mode string, t toolSpec, ask bool) bool {
	switch {
	case mode == "":
		return ask
	case t.source == "scratch" && t.name != "edit_file":
		return mode == "software"
	case mode == "software":
		return ask
	case t.source == "question" || t.source == "computer" || t.source == "plan" || t.name == "project_write" || t.name == "trusted_write":
		return true
	case strings.HasPrefix(t.source, "bqm-"):
		return !t.allow
	default:
		return false
	}
}

func permitFromApproval(a approval) (turnPermit, bool) {
	if a.ctx == nil {
		return turnPermit{}, false
	}
	v, ok := a.ctx.Value(personalTurnKey{}).(turnPermit)
	return v, ok
}
