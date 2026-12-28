package native

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	oauthClientSecret = "bq_mcp_client_secret"
	oauthGrantSecret  = "bq_mcp_oauth_grant"
)

func eraseConnectorSecret(tx *sql.Tx, id string) error {
	_, e := tx.Exec(
		"DELETE FROM credential_secrets WHERE scope_id=? AND credential_kind IN (?,?,?)",
		id,
		connectorKey,
		oauthClientSecret,
		oauthGrantSecret,
	)
	return e
}

func (s *Service) setConnectorHeaders(tx *sql.Tx, cfg M, id string, h M) error {
	if _, e := tx.Exec("DELETE FROM credential_secrets WHERE credential_kind=? AND scope_id=?", connectorKey, id); e != nil {
		return e
	}
	mask := M{}
	for k := range h {
		if !strings.HasPrefix(str(cfg, "url"), stdioPrefix) {
			switch http.CanonicalHeaderKey(k) {
			case "Proxy-Authorization",
				"Cookie",
				"Host",
				"Content-Length",
				"Transfer-Encoding",
				"Connection",
				"Mcp-Session-Id",
				"Mcp-Protocol-Version":
				return errors.New("不能覆盖传输层或会话请求头")
			}
		}
		mask[k] = "••••"
	}
	if len(h) > 0 {
		if _, e := s.secret(tx, connectorKey, id, encode(h)); e != nil {
			return e
		}
	}
	cfg["headers"], cfg["has_key"], cfg["tool_permissions"], cfg["tools"] = mask, len(h) > 0, M{}, []any{}
	return nil
}

func validOAuthValue(value string) bool {
	return len(value) <= 4096 && !strings.ContainsAny(value, "\n\r\x00")
}
func (s *Service) applyConnectorAuth(tx *sql.Tx, cfg M, id string, m M) error {
	if key, ok := m["connector_id"].(string); ok && key != "" {
		if cfg["connector_id"] != nil && cfg["connector_id"] != key {
			return noAccess
		}
		cfg["connector_id"] = key
	}
	info := knownConnector(str(cfg, "connector_id"))
	raw := str(cfg, "url")
	if str(cfg, "connector_id") != "" && (info.id == "" || raw != info.target) {
		return errors.New("连接地址与应用目录不一致")
	}
	active := cfg["use_oauth"] == true
	if enabled, ok := m["use_oauth"].(bool); ok {
		active = enabled
	}
	if active && (strings.HasPrefix(raw, stdioPrefix) || info.token()) {
		return errors.New("此连接方式不支持 OAuth")
	}
	if info.id != "" && !info.token() && !active {
		return errors.New("请使用该应用的 OAuth 登录")
	}
	if !active {
		if cfg["use_oauth"] == true {
			if _, e := tx.Exec("DELETE FROM credential_secrets WHERE scope_id=? AND credential_kind IN (?,?)", id, oauthClientSecret, oauthGrantSecret); e != nil {
				return e
			}
			for _, k := range []string{"oauth_callback_host", "oauth_callback_port", "oauth_scopes", "has_oauth_client_secret", "oauth_client_id", "oauth_resource", "oauth_issuer", "slack_permissions"} {
				delete(cfg, k)
			}
			cfg["tools"], cfg["tool_permissions"] = []any{}, M{}
		}
		cfg["use_oauth"] = false
		return nil
	}
	for name := range obj(cfg["headers"]) {
		if strings.EqualFold(name, "Authorization") {
			return errors.New("OAuth 和访问令牌不能同时设置，请先清除已保存的令牌")
		}
	}
	previous := authSignature(cfg)
	cfg["use_oauth"] = true
	oldClient, oldIssuer := str(cfg, "oauth_client_id"), str(cfg, "oauth_issuer")
	for _, k := range []string{"oauth_client_id", "oauth_callback_host", "oauth_issuer", "oauth_resource"} {
		if v, ok := m[k].(string); ok {
			if !validOAuthValue(v) {
				return errors.New("OAuth 参数无效或过长")
			}
			cfg[k] = strings.TrimSpace(v)
		}
	}
	host := str(cfg, "oauth_callback_host")
	if host == "" {
		cfg["oauth_callback_host"] = "127.0.0.1"
	} else if host != "127.0.0.1" && host != "localhost" {
		return errors.New("回调须使用本机回环地址")
	}
	if v, ok := m["oauth_callback_port"]; ok {
		if v != nil && visualRange(m, "oauth_callback_port", 1024, 65535, true) != nil {
			return errors.New("OAuth 回调端口需在 1024 至 65535 之间")
		}
		cfg["oauth_callback_port"] = v
	}
	if issuer := str(cfg, "oauth_issuer"); issuer != "" && (!safeEndpoint(issuer) || info.id != "") {
		return errors.New("自定义 OAuth 发行方地址无效")
	}
	if resource := str(cfg, "oauth_resource"); resource != "" {
		target, _ := url.Parse(raw)
		audience, e := url.Parse(resource)
		if e != nil || !safeEndpoint(resource) || target == nil || !strings.EqualFold(audience.Host, target.Host) ||
			audience.Scheme != target.Scheme {
			return errors.New("OAuth 资源地址需要与服务器同源")
		}
	}
	for _, key := range []string{"oauth_scopes", "slack_permissions"} {
		if val, ok := m[key]; ok {
			items, e := importNames(val)
			if e != nil {
				return errors.New("OAuth 权限范围无效")
			}
			if key == "slack_permissions" {
				for _, p := range items {
					if !slices.Contains([]string{"private", "messages", "send", "upload"}, p.(string)) {
						return errors.New("Slack 权限无效")
					}
				}
			}
			cfg[key] = items
		}
	}
	secret := str(m, "oauth_client_secret")
	if !validOAuthValue(secret) || secret != "" && str(cfg, "oauth_client_id") == "" {
		return errors.New("请检查 OAuth 客户端 ID 和密钥")
	}
	if oldClient != str(cfg, "oauth_client_id") || oldIssuer != str(cfg, "oauth_issuer") ||
		m["clear_oauth_secret"] == true {
		if _, e := tx.Exec("DELETE FROM credential_secrets WHERE scope_id=? AND credential_kind=?", id, oauthClientSecret); e != nil {
			return e
		}
		cfg["has_oauth_client_secret"] = false
	}
	if secret != "" {
		if _, e := s.secret(tx, oauthClientSecret, id, secret); e != nil {
			return e
		}
		cfg["has_oauth_client_secret"] = true
	}
	if previous != authSignature(cfg) || secret != "" || m["clear_oauth_secret"] == true {
		if _, e := tx.Exec("DELETE FROM credential_secrets WHERE scope_id=? AND credential_kind=?", id, oauthGrantSecret); e != nil {
			return e
		}
		cfg["tool_permissions"], cfg["tools"] = M{}, []any{}
	}
	return nil
}
func authSignature(c M) string {
	return encode(
		[]any{
			c["use_oauth"],
			c["url"],
			c["connector_id"],
			c["oauth_client_id"],
			c["oauth_callback_host"],
			c["oauth_callback_port"],
			c["oauth_resource"],
			c["oauth_issuer"],
			c["oauth_scopes"],
			c["slack_permissions"],
		},
	)
}

func (s *Service) clearConnectors(r *http.Request, m M) (M, error) {
	if m["confirmed"] != true || !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	items, e := rows(tx, "SELECT config AS data_json FROM bq_connectors WHERE id LIKE 'bqm-%' ORDER BY id")
	if e != nil {
		return nil, e
	}
	for _, item := range items {
		cfg := obj(item["data"])
		id := str(cfg, "id")
		if err := eraseConnectorSecret(tx, id); err != nil {
			return nil, err
		}
		cfg["headers"], cfg["has_key"], cfg["has_oauth_client_secret"] = M{}, false, false
		cfg["tools"], cfg["tool_permissions"], cfg["updated_at"] = []any{}, M{}, randomID()
		cfg["is_enabled"] = false
		if _, e = tx.Exec("UPDATE bq_connectors SET config=? WHERE id=?", encode(cfg), id); e != nil {
			return nil, e
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, item := range items {
		s.revoke(str(obj(item["data"]), "id"))
	}
	return M{"cleared": len(items)}, nil
}
