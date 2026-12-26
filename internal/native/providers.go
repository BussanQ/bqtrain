package native

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"bqtrain/internal/studio"
)

// OwnerRoute lets ordinary owner requests reach Go even in Studio inference mode.
// Unsupported actions still fall through to the authenticated Studio client.
func OwnerRoute(path string) bool {
	if nativeWorkspacePath(strings.TrimPrefix(path, "/api/")) || strings.HasPrefix(path, "/api/rag/") {
		return true
	}
	switch path {
	case "/api/settings/llama-cpp-path", "/api/settings/default-engine", "/api/settings/native-runtime":
		return true
	}
	return strings.HasPrefix(path, "/api/llama/") || strings.HasPrefix(path, "/api/inference/tool-") || strings.HasPrefix(path, "/api/providers/") || strings.HasPrefix(path, "/api/chat/") || strings.HasPrefix(path, "/api/inference/chat") || path == "/api/inference/cancel" || path == "/api/inference/active-generations" || path == "/v1/chat/completions"
}

const providerKey = "provider_api_key"

var providerPresets = []struct{ kind, name, base string }{
	{"openai", "OpenAI", "https://api.openai.com/v1"},
	{"deepseek", "DeepSeek", "https://api.deepseek.com/v1"},
	{"qwen", "通义千问", "https://dashscope.aliyuncs.com/compatible-mode/v1"},
	{"ollama", "Ollama", "http://localhost:11434/v1"},
	{"custom", "自定义兼容接口", ""},
}

func nativeProvider(kind, api string) bool {
	for _, p := range providerPresets {
		if p.kind == kind {
			return api == "chat_completions" || api == "responses" || api == ""
		}
	}
	return false
}

func ownerSchema(db *sql.DB) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`CREATE TABLE IF NOT EXISTS llm_providers(id TEXT PRIMARY KEY,provider_type TEXT NOT NULL,display_name TEXT NOT NULL,base_url TEXT NOT NULL,is_enabled INTEGER NOT NULL DEFAULT 1,created_at TEXT NOT NULL,updated_at TEXT NOT NULL)`); e != nil {
		return e
	}
	for table, cols := range map[string][]string{
		"chat_threads": {"sleep_until INTEGER", "modified_at INTEGER", "settings_json TEXT", "forked_from_thread_id TEXT", "model_gguf_variant TEXT", "scheduled_task_id TEXT"},
		"llm_providers": {
			"models_json TEXT NOT NULL DEFAULT '[]'", "manual_models_json TEXT NOT NULL DEFAULT '[]'",
			"image_models_json TEXT NOT NULL DEFAULT '[]'", "available_image_models_json TEXT NOT NULL DEFAULT '[]'",
			"video_models_json TEXT NOT NULL DEFAULT '[]'", "available_video_models_json TEXT NOT NULL DEFAULT '[]'",
			"available_models_json TEXT NOT NULL DEFAULT '[]'", "api_type TEXT NOT NULL DEFAULT 'chat_completions'",
			"max_output_tokens INTEGER", "auto_compact_tokens INTEGER",
			"first_token_timeout_minutes INTEGER", "auto_compact_percent INTEGER",
			"auto_compact_percent_by_model_json TEXT", "compaction_mode TEXT", "reasoning_config_json TEXT", "extra_headers_json TEXT",
			"shared INTEGER NOT NULL DEFAULT 0", "request_usage INTEGER NOT NULL DEFAULT 0", "remote_tools_only INTEGER NOT NULL DEFAULT 0",
		},
	} {
		info, e := rows(tx, "PRAGMA table_info("+table+")")
		if e != nil {
			return e
		}
		for _, col := range cols {
			name, _, _ := strings.Cut(col, " ")
			if !slices.ContainsFunc(info, func(r M) bool { return r["name"] == name }) {
				if _, e = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + col); e != nil {
					return e
				}
			}
		}
	}
	// Studio installs its own wake trigger, with additional event support.
	if _, e = tx.Exec(`CREATE TRIGGER IF NOT EXISTS chat_message_wakes_thread AFTER INSERT ON chat_messages
 WHEN NEW.role='user' BEGIN
 UPDATE chat_threads SET sleep_until=NULL WHERE sleep_until IS NOT NULL AND
 (id=NEW.thread_id OR pair_id=(SELECT pair_id FROM chat_threads WHERE id=NEW.thread_id));
 END`); e != nil {
		return e
	}
	return tx.Commit()
}

const providerSelect = `SELECT id,provider_type,display_name,base_url,is_enabled,created_at,updated_at,models_json,manual_models_json,available_models_json,image_models_json,available_image_models_json,video_models_json,available_video_models_json,api_type,max_output_tokens,first_token_timeout_minutes,auto_compact_percent,compaction_mode,reasoning_config_json,extra_headers_json,shared,request_usage,remote_tools_only,EXISTS(SELECT 1 FROM credential_secrets WHERE credential_kind='provider_api_key' AND scope_id=llm_providers.id) has_api_key FROM llm_providers`

var providerModelFields = []string{"models", "manual_models", "available_models", "image_models", "available_image_models", "video_models", "available_video_models"}

func providerRows(db reader, suffix string, args ...any) ([]M, error) {
	ps, e := rows(db, providerSelect+suffix, args...)
	for _, p := range ps {
		p["shared"] = num(p, "shared") == 1
		p["has_api_key"] = num(p, "has_api_key") == 1
		p["auth_kind"] = "api_key"
		p["native"] = nativeProvider(str(p, "provider_type"), str(p, "api_type"))
		p["extra_headers"] = obj(p["extra_headers"])
		for _, k := range providerModelFields {
			if p[k] == nil {
				p[k] = []any{}
			}
		}
	}
	return ps, e
}

func providerByID(db reader, id string) (M, error) {
	ps, e := providerRows(db, " WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	if len(ps) == 0 {
		return nil, errors.New("未找到模型提供商")
	}
	return ps[0], nil
}

func (s *Service) providers(r *http.Request, path string, m M, c *studio.Client) (any, error) {
	if path == "public-key" && r.Method == "GET" {
		return s.credentials.public()
	}
	if r.Method == "GET" && (path == "registry" || path == "") {
		var out []M
		if path == "registry" {
			for _, p := range providerPresets {
				out = append(out, M{"provider_type": p.kind, "display_name": p.name, "base_url": p.base, "model_ids_editable": true, "base_url_editable": true, "auth_kind": "api_key", "default_models": []string{}, "native": true})
			}
		} else {
			var e error
			out, e = providerRows(s.db, " ORDER BY created_at,id")
			if e != nil {
				return nil, e
			}
		}
		if c != nil {
			var more []M
			ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
			defer cancel()
			if (path == "registry" || slices.ContainsFunc(out, func(p M) bool { return p["native"] != true })) && c.Get(ctx, r.URL.RequestURI(), &more) == nil {
				for _, p := range more {
					if nativeProvider(str(p, "provider_type"), str(p, "api_type")) {
						continue
					}
					if path == "" {
						out = slices.DeleteFunc(out, func(x M) bool { return x["id"] == p["id"] })
					}
					out = append(out, p)
				}
			}
		}
		for _, p := range out {
			publicProvider(p)
		}
		return out, nil
	}
	if strings.Contains(path, "/") {
		return nil, pass
	}
	if m["api_key"] != nil {
		return nil, invalidCredential
	}
	probe := path == "models" || path == "test"
	id := path
	if probe {
		id = str(m, "provider_id")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	p := M{"api_type": "chat_completions", "provider_type": m["provider_type"], "is_enabled": true, "compaction_mode": "summary"}
	for _, k := range providerModelFields {
		p[k] = []any{}
	}
	if id != "" {
		p, e = providerByID(tx, id)
		if e != nil {
			return nil, e
		}
		if p["native"] != true && !(p["provider_type"] == "custom" && (m["api_type"] == "chat_completions" || m["api_type"] == "responses")) {
			return nil, pass
		}
		if !probe {
			switch r.Method {
			case "GET":
				return publicProvider(p), nil
			case "DELETE":
				if _, e = tx.Exec("DELETE FROM credential_secrets WHERE credential_kind=? AND scope_id=?", providerKey, id); e != nil {
					return nil, e
				}
				if _, e = tx.Exec("DELETE FROM llm_providers WHERE id=?", id); e != nil {
					return nil, e
				}
				e = tx.Commit()
				if e == nil {
					s.revoke("provider:" + id)
				}
				return M{"success": true}, e
			case "PUT":
			default:
				return nil, errors.New("提供商操作无效")
			}
		}
		if m["provider_type"] != nil && m["provider_type"] != p["provider_type"] {
			return nil, errors.New("提供商类型不匹配")
		}
	}
	if (probe || id == "") && r.Method != "POST" {
		return nil, errors.New("需要 POST 请求")
	}
	if probe && id != "" && p["is_enabled"] != true {
		return nil, errors.New("提供商已停用")
	}
	oldURL := str(p, "base_url")
	for _, k := range append([]string{"display_name", "base_url", "api_type", "is_enabled", "extra_headers", "reasoning_config", "max_output_tokens", "first_token_timeout_minutes", "auto_compact_percent", "compaction_mode", "request_usage", "remote_tools_only", "shared"}, providerModelFields...) {
		if v, ok := m[k]; ok {
			p[k] = v
		}
	}
	if !nativeProvider(str(p, "provider_type"), str(p, "api_type")) {
		if nativeProvider(str(p, "provider_type"), "") && !(p["provider_type"] == "custom" && p["api_type"] == "systemone") {
			return nil, errors.New("请求协议无效")
		}
		return nil, pass
	}
	if id == "" && str(p, "base_url") == "" {
		for _, preset := range providerPresets {
			if preset.kind == p["provider_type"] {
				p["base_url"] = preset.base
			}
		}
	}
	if id != "" && strings.TrimRight(oldURL, "/") != strings.TrimRight(str(p, "base_url"), "/") && m["extra_headers"] == nil {
		p["extra_headers"] = M{}
	}
	if e = validateProvider(p); e != nil {
		return nil, e
	}
	var key string
	clearKey := m["clear_api_key"] == true
	if m["encrypted_api_key"] != nil {
		if clearKey {
			return nil, invalidCredential
		}
		key, e = s.credentials.open(str(m, "encrypted_api_key"))
		if e != nil {
			return nil, e
		}
	}
	if id != "" && strings.TrimRight(oldURL, "/") != p["base_url"] && key == "" && !clearKey && p["has_api_key"] == true {
		return nil, errors.New("修改地址时请重新输入或清除密钥")
	}
	if probe {
		if key == "" && !clearKey && p["has_api_key"] == true {
			key, e = s.secret(tx, providerKey, id, "")
			if e != nil || key == "" {
				return nil, invalidCredential
			}
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		con := connection{p, key}
		if path == "models" {
			if m["include_media_models"] == true {
				return con.providerCatalog(ctx)
			}
			return con.models(ctx)
		}
		if model := strings.TrimSpace(str(m, "model_id")); model != "" {
			var res *http.Response
			res, e = con.complete(ctx, M{"model": model, "messages": []any{M{"role": "user", "content": "Hi"}}, "max_tokens": 16, "stream": false})
			if e == nil {
				res.Body.Close()
			}
		} else {
			_, e = con.models(ctx)
		}
		if e != nil {
			return M{"success": false, "message": e.Error()}, nil
		}
		return M{"success": true, "message": "连接成功"}, nil
	}
	if strings.TrimSpace(str(p, "display_name")) == "" || len(str(p, "display_name")) > 512 {
		return nil, errors.New("请填写显示名称")
	}
	if id == "" {
		id = randomID()[:16]
	}
	if clearKey {
		_, e = tx.Exec("DELETE FROM credential_secrets WHERE credential_kind=? AND scope_id=?", providerKey, id)
	} else if key != "" {
		_, e = s.secret(tx, providerKey, id, key)
	}
	if e != nil {
		return nil, invalidCredential
	}
	timestamp := time.Now().UTC().Format(time.RFC3339Nano)
	_, e = tx.Exec(`INSERT INTO llm_providers(
 id, provider_type, display_name, base_url, api_type, is_enabled, models_json, manual_models_json,
 available_models_json, image_models_json, available_image_models_json, video_models_json, available_video_models_json,
 extra_headers_json, reasoning_config_json, max_output_tokens,
 first_token_timeout_minutes, auto_compact_percent, compaction_mode, request_usage,
 remote_tools_only, shared, created_at, updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET
 display_name=excluded.display_name,base_url=excluded.base_url,api_type=excluded.api_type,is_enabled=excluded.is_enabled,
 models_json=excluded.models_json,manual_models_json=excluded.manual_models_json,available_models_json=excluded.available_models_json,
 image_models_json=excluded.image_models_json,available_image_models_json=excluded.available_image_models_json,
 video_models_json=excluded.video_models_json,available_video_models_json=excluded.available_video_models_json,
 extra_headers_json=excluded.extra_headers_json,reasoning_config_json=excluded.reasoning_config_json,
 max_output_tokens=excluded.max_output_tokens,first_token_timeout_minutes=excluded.first_token_timeout_minutes,
 auto_compact_percent=excluded.auto_compact_percent,compaction_mode=excluded.compaction_mode,
 request_usage=excluded.request_usage,remote_tools_only=excluded.remote_tools_only,shared=excluded.shared,updated_at=excluded.updated_at`,
		id, p["provider_type"], p["display_name"], p["base_url"], p["api_type"], p["is_enabled"] == true,
		encode(p["models"]), encode(p["manual_models"]), encode(p["available_models"]),
		encode(p["image_models"]), encode(p["available_image_models"]), encode(p["video_models"]), encode(p["available_video_models"]),
		encode(p["extra_headers"]),
		encode(p["reasoning_config"]), p["max_output_tokens"], p["first_token_timeout_minutes"], p["auto_compact_percent"],
		p["compaction_mode"], p["request_usage"] == true, p["remote_tools_only"] == true, p["shared"] == true, timestamp, timestamp)
	if e != nil {
		return nil, e
	}
	p, e = providerByID(tx, id)
	if e != nil {
		return nil, e
	}
	e = tx.Commit()
	if e == nil {
		s.revoke("provider:" + id)
	}
	return p, e
}

var headerName = regexp.MustCompile("^[a-zA-Z0-9_-]{1,64}$")

func validateProvider(p M) error {
	base := strings.TrimRight(strings.TrimSpace(str(p, "base_url")), "/")
	u, e := url.Parse(base)
	if e != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.ContainsAny(base, "#\\") || u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback() || net.ParseIP(u.Hostname()).IsPrivate())) {
		return errors.New("请使用 HTTPS 或本机、内网 HTTP 地址，不含凭据、查询参数或片段")
	}
	p["base_url"] = base
	if p["api_type"] != "chat_completions" && p["api_type"] != "responses" {
		return errors.New("请求协议无效")
	}
	for _, k := range []string{"is_enabled", "shared", "remote_tools_only", "request_usage"} {
		if _, ok := p[k].(bool); !ok && p[k] != nil {
			return errors.New("提供商开关无效")
		}
	}
	for k, limit := range map[string]int{"max_output_tokens": 1 << 30, "first_token_timeout_minutes": 10080, "auto_compact_percent": 100} {
		if p[k] != nil && (num(p, k) < 1 || num(p, k) > limit) {
			return errors.New("提供商数值设置无效")
		}
	}
	for _, k := range providerModelFields {
		ids, ok := p[k].([]any)
		if !ok {
			return errors.New("模型列表格式错误")
		}
		clean := []any{}
		seen := map[string]bool{}
		for _, v := range ids {
			id, _ := v.(string)
			id = strings.TrimSpace(id)
			if id == "" || len(id) > 1024 {
				return errors.New("无效模型 ID")
			}
			if !seen[id] {
				clean = append(clean, id)
				seen[id] = true
			}
		}
		p[k] = clean
	}
	if _, ok := p["extra_headers"].(M); !ok && p["extra_headers"] != nil {
		return errors.New("附加请求头应为 JSON 对象")
	}
	if v := p["compaction_mode"]; v != nil && v != "summary" && v != "rolling" && v != "checkpoint" {
		return errors.New("未知压缩模式")
	}
	if p["reasoning_config"] != nil {
		r := obj(p["reasoning_config"])
		_, ok := r["enabled"].(bool)
		if !ok || len(r) != 2 || !slices.Contains([]string{"thinking", "reasoning", "reasoning_effort", "chat_template_kwargs.enable_thinking"}, str(r, "style")) || r["enabled"] == true && p["api_type"] != "chat_completions" {
			return errors.New("此思考参数仅支持 Chat Completions")
		}
	}
	h := obj(p["extra_headers"])
	if len(h) > 16 {
		return errors.New("附加请求头过多")
	}
	for name, v := range h {
		value, ok := v.(string)
		if !ok || !headerName.MatchString(name) || len(value) > 1024 || strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("附加请求头无效")
		}
		if reservedHeader(name) {
			return errors.New("禁止设置敏感或保留请求头")
		}
	}
	p["extra_headers"] = h
	return nil
}

func reservedHeader(name string) bool {
	low := strings.ToLower(strings.ReplaceAll(name, "_", "-"))
	switch low {
	case "host", "content-type", "content-length", "connection", "transfer-encoding", "te", "trailer", "upgrade", "keep-alive", "cookie", "set-cookie", "forwarded":
		return true
	}
	for _, word := range []string{"authorization", "api-key", "apikey", "token", "secret", "password", "x-forwarded-"} {
		if strings.Contains(low, word) {
			return true
		}
	}
	return false
}

// Old stores may contain URL credentials or sensitive legacy headers. They
// must not cross the gateway, even if the endpoint itself is no longer usable.
func publicProvider(p M) M {
	if u, e := url.Parse(str(p, "base_url")); e != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		p["base_url"] = ""
	}
	h := obj(p["extra_headers"])
	for key := range h {
		if reservedHeader(key) {
			delete(h, key)
		}
	}
	delete(p, "api_key")
	delete(p, "encrypted_api_key")
	return p
}
