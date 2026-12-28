package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const agentSchema = `
CREATE TABLE IF NOT EXISTS bq_connectors(id TEXT PRIMARY KEY,config TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS bq_books(id TEXT PRIMARY KEY,name TEXT NOT NULL,description TEXT NOT NULL,createdAt INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS bq_documents(id TEXT PRIMARY KEY,scope TEXT NOT NULL,filename TEXT NOT NULL,createdAt INTEGER NOT NULL,UNIQUE(scope,filename));
CREATE TABLE IF NOT EXISTS bq_chunks(id TEXT PRIMARY KEY,doc TEXT NOT NULL REFERENCES bq_documents(id) ON DELETE CASCADE,content TEXT NOT NULL,embedding BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS bq_doc_chunks ON bq_chunks(doc);
`

type approvalReply struct {
	allowed bool
	answer  string
}
type approval struct {
	desktop  bool
	session  string
	decision chan approvalReply
	question bool
	ctx      context.Context
}
type agentOperation struct {
	cancel    context.CancelFunc
	resources []string
}
type agentHub struct {
	permits map[string]turnPermit
	epoch   uint64
	code    map[string]*codeRun
	tasks   map[string]context.CancelFunc
	sync.Mutex
	pending map[string]approval
	running map[string]agentOperation
}

func (s *Service) owner() bool {
	return s.ctx.Err() == nil && (s.OwnerActive == nil || s.OwnerActive())
}
func (s *Service) agentContext(parent context.Context, resources ...string) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	id := randomID()
	h := &s.agent
	h.Lock()
	if h.running == nil {
		h.running = map[string]agentOperation{}
	}
	h.running[id] = agentOperation{cancel, resources}
	h.Unlock()
	go func() {
		tick := time.NewTicker(300 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if !s.owner() {
					cancel()
					return
				}
			}
		}
	}()
	return ctx, func() { cancel(); stop(); h.Lock(); delete(h.running, id); h.Unlock() }
}

// A permission edit invalidates pending approvals as well as open transports.
// No database access while holding the hub lock.
func (s *Service) revoke(resource string) {
	h := &s.agent
	h.Lock()
	defer h.Unlock()
	// Pending one-use grants are intentionally short lived. Invalidate them
	// on any policy change, including one racing the native dialog.
	h.epoch++
	clear(h.permits)
	for id, job := range h.code {
		if resource == "threads/"+job.thread || resource == "sandbox" {
			job.cancel()
			delete(h.code, id)
		}
	}
	for _, op := range h.running {
		if slices.Contains(op.resources, resource) {
			op.cancel()
		}
	}
}
func connector(db reader, id string) (M, error) {
	row, e := one(db, "SELECT config AS value_json FROM bq_connectors WHERE id=?", id)
	if e != nil {
		return nil, errors.New("连接器不存在，请先配置并刷新工具")
	}
	return obj(row["value"]), nil
}

const connectorKey = "bq_mcp_headers"

func (s *Service) headers(db secretStore, id string) (M, error) {
	raw, e := s.secret(db, connectorKey, id, "")
	h := M{}
	if e != nil || raw != "" && json.Unmarshal([]byte(raw), &h) != nil {
		return nil, invalidCredential
	}
	return h, nil
}
func connectorDisabled(m M, name string) bool {
	return slices.Contains(list(m["disabled_tools"]), any(name)) ||
		m["allowed_tools"] != nil && !slices.Contains(list(m["allowed_tools"]), any(name))
}
func publicConnector(m M) M {
	disabled := list(m["disabled_tools"])
	for _, tool := range list(m["tools"]) {
		name := str(obj(tool), "name")
		if connectorDisabled(m, name) && !slices.Contains(disabled, any(name)) {
			disabled = append(disabled, name)
		}
	}
	m["disabled_tools"] = disabled
	delete(m, "tools")
	return m
}
func (s *Service) connectors(r *http.Request, p string, m M) (any, error) {
	method := r.Method
	path := strings.TrimPrefix(p, "mcp/servers/")
	search := p == "settings/web-search"
	if search {
		path = "search"
	}
	if strings.HasPrefix(path, "oauth/") {
		if !s.cfg.Tools || location(r.Context()).Remote {
			return nil, noAccess
		}
		return s.loginRoute(r, path, m)
	}
	if method == "POST" && path == "clear-data" {
		return s.clearConnectors(r, m)
	}
	if !s.cfg.Tools && method != "GET" && method != "DELETE" && !(method == "PUT" && m["is_enabled"] == false) &&
		!strings.HasSuffix(path, "/clear-data") {
		return nil, errors.New("运行环境已禁用工具")
	}
	if path == "builtins" || strings.HasPrefix(path, "builtins/") {
		return s.editorRoute(r, path, m)
	}
	switch path {
	case "parse", "import", "import/local", "import/local/scan", "import/local/token":
		return s.importConnector(r, path, m)
	case "google-client":
		return s.replaceGoogleClient(r, m)
	case "connectors":
		if method == "GET" {
			return catalogConnectorRows(), nil
		}
	case "auth-state":
		if method == "GET" {
			return s.connectorAuthState()
		}
	case "stdio/encode":
		spec, e := commandSpec(m)
		if e != nil {
			return nil, e
		}
		return M{"url": stdioPrefix + base64.RawURLEncoding.EncodeToString([]byte(encode(spec)))}, nil
	case "stdio/decode":
		return parseStdio(str(m, "url"))
	case "":
		if method == "GET" {
			config, e := rows(s.db, "SELECT config AS value_json FROM bq_connectors WHERE id!='search' ORDER BY rowid")
			items := []M{}
			for _, row := range config {
				items = append(items, publicConnector(obj(row["value"])))
			}
			return items, e
		}
	}
	id, op, _ := strings.Cut(path, "/")
	if method == "POST" && strings.HasPrefix(id, "bqm-") {
		switch op {
		case "ui-resource", "ui-frame", "ui-tool-call", "ui-close":
			return s.appRoute(r, id, op, m)
		case "account":
			return s.connectorAccount(r, id, m)
		case "oauth/start":
			return s.startConnectorLogin(r, id, m)
		case "oauth/sign-out":
			return s.connectorSignOut(r, id, m)
		}
	}
	test := id == "test" && method == "POST"
	if test {
		id = str(m, "server_id")
	}
	if id != "" && !strings.HasPrefix(id, "bqm-") && !search {
		return nil, errors.New("不支持该连接方式")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cfg := M{"is_enabled": false, "disabled_tools": []any{}, "tool_permissions": M{}, "tools": []any{}}
	if id != "" {
		old, err := connector(tx, id)
		if err == nil {
			cfg = old
		} else if !search {
			return nil, err
		}
	} else {
		id = "bqm-" + randomID()
	}
	if method == "GET" {
		if op == "tools" {
			return cfg["tools"], nil
		}
		return publicConnector(cfg), nil
	}
	if stamp := str(m, "if_updated_at"); stamp != "" && stamp != cfg["updated_at"] {
		return nil, errors.New("配置已改变，请刷新")
	}
	if stamp := r.URL.Query().Get("if_updated_at"); stamp != "" && stamp != cfg["updated_at"] {
		return nil, errors.New("配置已改变，请刷新")
	}
	erase := func() error { return eraseConnectorSecret(tx, id) }
	if method == "DELETE" && op == "" {
		if e = erase(); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("DELETE FROM bq_connectors WHERE id=?", id); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e == nil {
			s.revoke(id)
		}
		return M{"ok": true}, e
	}
	if test || op == "refresh" && method == "POST" {
		ctx, release := s.agentContext(r.Context(), id)
		defer release()
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		raw := str(cfg, "url")
		h, e := s.headers(tx, id)
		if e != nil {
			return nil, e
		}
		if test {
			if raw != str(m, "url") {
				h = M{}
			}
			raw = str(m, "url")
			if v, ok := m["headers"]; ok {
				h = obj(v)
			}
		}
		tx.Rollback()
		legacy := cfg["legacy_sse"] == true
		if test {
			legacy = m["legacy_sse"] == true
		}
		if test && m["use_oauth"] == true && (cfg["use_oauth"] != true || raw != str(cfg, "url")) {
			return M{"ok": false, "sign_in_required": true}, nil
		}
		if !test || raw == str(cfg, "url") && m["use_oauth"] == true {
			h, e = s.authorizeConnector(ctx, cfg, h)
			if errors.Is(e, signInRequired) {
				return M{"ok": false, "sign_in_required": true}, nil
			}
			if e != nil {
				return nil, e
			}
		}
		appID := str(cfg, "connector_id")
		if test && str(m, "connector_id") != "" {
			if appID != "" && appID != str(m, "connector_id") {
				return nil, noAccess
			}
			appID = str(m, "connector_id")
		}
		var tools []any
		var verified bool
		if cfg["builtin_id"] != nil {
			if test || location(r.Context()).Remote {
				return nil, noAccess
			}
			tools, verified, e = s.editorDiscover(ctx, cfg, false)
		} else {
			tools, verified, e = s.discoverConnector(ctx, appID, raw, h, legacy)
		}
		if e != nil {
			return nil, e
		}
		if test && appID == "slack" {
			tools = scopedConnectorTools(m, tools)
		} else {
			tools = scopedConnectorTools(cfg, tools)
		}
		if !test && encode(cfg["tools"]) != encode(tools) {
			stamp := cfg["updated_at"]
			cfg["tools"], cfg["tool_permissions"], cfg["updated_at"] = tools, M{}, randomID()
			res, e := s.db.ExecContext(
				ctx,
				"UPDATE bq_connectors SET config=? WHERE id=? AND json_extract(config,'$.updated_at')=?",
				encode(cfg),
				id,
				stamp,
			)
			if e != nil {
				return nil, e
			}
			if n, _ := res.RowsAffected(); n != 1 {
				return nil, errors.New("配置已改变，请重新刷新")
			}
			s.revoke(id)
		}
		return M{"ok": true, "tool_count": len(tools), "verified": verified, "server": publicConnector(cfg)}, nil
	}
	if !(method == "PUT" && path != "" && op == "" || method == "POST" && (path == "" || op == "clear-data" || search)) {
		return nil, errors.New("连接器操作无效")
	}
	if op == "clear-data" {
		if err := erase(); err != nil {
			return nil, err
		}
		cfg["has_oauth_client_secret"] = false
		m = M{"headers": nil, "clear_oauth_secret": true}
	}
	if search {
		if enabled, ok := m["images_enabled"].(bool); ok {
			cfg["images_enabled"] = enabled
		}
		if _, ok := m["key"]; ok {
			m["headers"] = nil
			if key := str(m, "key"); key != "" {
				m["headers"] = M{"Authorization": "Bearer " + key}
			}
		}
		if m["headers"] != nil && m["key"] == nil {
			return nil, invalidServer
		}
	} else if m["display_name"] != nil {
		cfg["display_name"] = strings.TrimSpace(str(m, "display_name"))
	}
	if !search && str(cfg, "display_name") == "" {
		return nil, errors.New("请输入名称")
	}
	if legacy, ok := m["legacy_sse"].(bool); ok && legacy != (cfg["legacy_sse"] == true) {
		cfg["legacy_sse"], cfg["tools"], cfg["tool_permissions"] = legacy, []any{}, M{}
	}
	if enabled, ok := m["is_enabled"].(bool); ok {
		cfg["is_enabled"] = enabled
	}
	if raw, ok := m["url"].(string); ok && raw != str(cfg, "url") {
		if str(cfg, "url") != "" {
			if e = erase(); e != nil {
				return nil, e
			}
			cfg["has_oauth_client_secret"] = false
			if _, ok := m["oauth_issuer"]; !ok {
				delete(cfg, "oauth_issuer")
			}
			if _, ok := m["oauth_resource"]; !ok {
				delete(cfg, "oauth_resource")
			}
		}
		cfg["url"], cfg["tools"], cfg["disabled_tools"] = raw, []any{}, []any{}
		if _, ok := m["headers"]; !ok {
			m["headers"] = nil
		}
	}
	if search && !safeEndpoint(str(cfg, "url")) {
		return nil, invalidServer
	}
	if cfg["builtin_id"] != nil {
		if location(r.Context()).Remote {
			return nil, noAccess
		}
		for key := range m {
			if op != "clear-data" &&
				!slices.Contains(
					[]string{"if_updated_at", "is_enabled", "disabled_tools", "tool_permissions", "allowed_tools"},
					key,
				) {
				return nil, noAccess
			}
		}
	}
	program := str(cfg, "program")
	if cfg["builtin_id"] == nil || cfg["editor_mode"] != "bridge" {
		program, e = checkEndpoint(str(cfg, "url"), obj(m["headers"]))
	}
	if e != nil {
		return nil, e
	}
	cfg["program"] = program
	if val, ok := m["headers"]; ok {
		if e = s.setConnectorHeaders(tx, cfg, id, obj(val)); e != nil {
			return nil, e
		}
	}
	if !search && cfg["builtin_id"] == nil {
		if m["google_client_source"] != nil {
			if location(r.Context()).Remote {
				return nil, noAccess
			}
			app := str(cfg, "connector_id")
			if app == "" {
				app = str(m, "connector_id")
			}
			if e = s.copyGoogleClient(tx, app, m); e != nil {
				return nil, e
			}
		}
		if e = s.applyConnectorAuth(tx, cfg, id, m); e != nil {
			return nil, e
		}
	}
	if raw, ok := m["image_input_mappings"]; ok {
		if e = setImageMappings(cfg, raw); e != nil {
			return nil, e
		}
	}
	if allow, ok := m["allowed_tools"]; ok {
		if list(allow) == nil {
			return nil, noAccess
		}
		for _, name := range list(allow) {
			if _, ok := name.(string); !ok {
				return nil, noAccess
			}
		}
		cfg["allowed_tools"] = allow
	}
	if raw, ok := m["disabled_tools"]; ok {
		if list(raw) == nil {
			return nil, noAccess
		}
		for _, name := range list(raw) {
			if _, ok := name.(string); !ok {
				return nil, noAccess
			}
		}

		cfg["disabled_tools"] = m["disabled_tools"]
		if len(list(cfg["tools"])) > 0 && m["tool_permissions"] != nil && m["allowed_tools"] == nil {
			// Freeze the explicit selection. Newly advertised tools stay disabled.
			allowed := []any{}
			for _, t := range list(cfg["tools"]) {
				name := str(obj(t), "name")
				if !slices.Contains(list(raw), any(name)) {
					allowed = append(allowed, name)
				}
			}
			cfg["allowed_tools"] = allowed
		}
	}
	for k, v := range obj(m["tool_permissions"]) {
		def := connectorTool(cfg, k)
		if def == nil || def["confirm_required"] == true && v == "allow" || v != "ask" && v != "allow" && v != "changes" {
			return nil, errors.New("工具权限无效，请刷新工具列表")
		}
		obj(cfg["tool_permissions"])[k] = v
	}
	cfg["id"], cfg["updated_at"] = id, randomID()
	_, e = tx.Exec("INSERT OR REPLACE INTO bq_connectors VALUES(?,?)", id, encode(cfg))
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(); e == nil {
		s.revoke(id)
	}
	return publicConnector(cfg), e
}

func webSearch(ctx context.Context, cfg, h M, query string) ([]M, error) {
	u, e := url.Parse(str(cfg, "url"))
	if e != nil {
		return nil, invalidServer
	}
	q := url.Values{"q": {query}, "format": {"json"}}
	if cfg["images_enabled"] == true {
		q.Set("categories", "general,images")
	}
	u.RawQuery = q.Encode()
	req, e := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	if e != nil {
		return nil, invalidServer
	}
	if key := str(h, "Authorization"); key != "" {
		req.Header.Set("Authorization", key)
	}
	res, e := providerClient.Do(req)
	if e != nil {
		return nil, errors.New("无法连接搜索服务")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("搜索失败 HTTP %d", res.StatusCode)
	}
	var data M
	if json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&data) != nil || list(data["results"]) == nil {
		return nil, errors.New("请配置支持 JSON 的 SearXNG 搜索地址")
	}
	out := []M{}
	for _, item := range list(data["results"]) {
		v := obj(item)
		link, e := url.Parse(str(v, "url"))
		if e != nil || link.Host == "" || link.User != nil || link.Scheme != "https" && link.Scheme != "http" {
			continue
		}
		if key := strings.TrimPrefix(str(h, "Authorization"), "Bearer "); key != "" && strings.Contains(encode(v), key) {
			continue
		}
		entry := M{
			"filename":   str(v, "title"),
			"url":        link.String(),
			"text":       str(v, "content"),
			"citationId": len(out) + 1,
			"chunkId":    randomID(),
		}
		if cfg["images_enabled"] == true {
			for _, key := range []string{"thumbnail_src", "thumbnail", "img_src"} {
				raw := str(v, key)
				if strings.HasPrefix(raw, "data:image/") || strings.HasPrefix(raw, "https://") ||
					strings.HasPrefix(raw, "http://") {
					entry["_thumbnail"] = raw
					break
				}
			}
		}
		out = append(out, entry)
		if len(out) >= 5 {
			break
		}
	}
	return out, nil
}
