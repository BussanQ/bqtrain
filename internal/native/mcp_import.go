package native

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/mattn/go-shellwords"
	"github.com/pelletier/go-toml/v2"
	"github.com/tailscale/hujson"
	"gopkg.in/yaml.v3"
)

const mcpImportMax = 2 << 20

type mcpConfigSource struct{ key, app, path string }

// Look up only published client configuration locations. Scanning is a
// separate local action. Startup, catalog reads and chat never call it.
func localMCPConfigs() []mcpConfigSource {
	home, e := os.UserHomeDir()
	if e != nil || !filepath.IsAbs(home) {
		return nil
	}
	config := join(home, ".config")
	switch runtime.GOOS {
	case "windows":
		config = join(home, "AppData", "Roaming")
	case "darwin":
		config = join(home, "Library", "Application Support")
	}
	codex := os.Getenv("CODEX_HOME")
	if !filepath.IsAbs(codex) {
		codex = join(home, ".codex")
	}
	claude := join(home, ".claude.json")
	if path := os.Getenv("CLAUDE_CONFIG_DIR"); filepath.IsAbs(path) {
		claude = join(path, ".claude.json")
	}
	out := []mcpConfigSource{
		{"claude-desktop", "Claude Desktop", join(config, "Claude", "claude_desktop_config.json")},
		{"claude-code", "Claude Code", claude},
		{"cursor", "Cursor", join(home, ".cursor", "mcp.json")},
		{"codex", "Codex", join(codex, "config.toml")},
		{"vscode", "VS Code", join(config, "Code", "User", "mcp.json")},
		{"gemini", "Gemini CLI", join(home, ".gemini", "settings.json")},
		{"opencode", "OpenCode", join(home, ".config", "opencode", "opencode.json")},
		{"opencode-jsonc", "OpenCode", join(home, ".config", "opencode", "opencode.jsonc")},
		{"hermes", "Hermes", join(home, ".hermes", "config.yaml")},
		{"lmstudio", "LM Studio", join(home, ".lmstudio", "mcp.json")},
	}
	if runtime.GOOS == "windows" {
		for _, packageID := range []string{"Claude_pzs8sxrjxfjjc", "AnthropicPBC.Claude_fnn82j28hfe8t"} {
			out = append(
				out,
				mcpConfigSource{
					"store-" + packageID,
					"Claude Desktop",
					join(
						home,
						"AppData",
						"Local",
						"Packages",
						packageID,
						"LocalCache",
						"Roaming",
						"Claude",
						"claude_desktop_config.json",
					),
				},
			)
		}
	}
	return out
}
func (c mcpConfigSource) read() (M, string, error) {
	info, e := os.Lstat(c.path)
	if e != nil {
		return nil, "", e
	}
	if !info.Mode().IsRegular() || info.Size() > mcpImportMax {
		return nil, "", errors.New("配置文件不是普通文件或过大")
	}
	f, e := os.Open(c.path)
	if e != nil {
		return nil, "", e
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !os.SameFile(info, st) || !st.Mode().IsRegular() {
		return nil, "", noAccess
	}
	data, e := io.ReadAll(io.LimitReader(f, mcpImportMax+1))
	if e != nil || len(data) > mcpImportMax {
		return nil, "", errors.New("无法读取配置文件")
	}
	config, err := decodeMCPConfig(data, filepath.Ext(c.path))
	return config, fmt.Sprintf("%x", sha256.Sum256(data)), err
}

func decodeMCPConfig(raw []byte, ext string) (M, error) {
	if len(raw) > mcpImportMax {
		return nil, errors.New("配置超过 2 MiB")
	}
	raw = bytes.TrimSpace(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")))
	var doc M
	var e error
	switch strings.ToLower(ext) {
	case ".toml":
		e = toml.Unmarshal(raw, &doc)
	case ".yaml", ".yml":
		e = yaml.Unmarshal(raw, &doc)
	default:
		raw, e = hujson.Standardize(raw)
		if e == nil {
			e = json.Unmarshal(raw, &doc)
		}
	}
	if e != nil || doc == nil {
		return nil, errors.New("无法解析 MCP 配置，请检查格式")
	}
	// Only accept JSON-compatible values, including for TOML and YAML.
	data, e := json.Marshal(doc)
	if e != nil || len(data) > mcpImportMax {
		return nil, errors.New("配置类型无效或过大")
	}
	var config M
	if json.Unmarshal(data, &config) != nil {
		return nil, invalidServer
	}
	return config, nil
}

func mcpImportDocument(m M) (M, error) {
	if cfg, ok := m["config"].(M); ok && len(encode(cfg)) <= mcpImportMax {
		return cfg, nil
	}
	raw := strings.TrimSpace(strings.TrimPrefix(str(m, "text"), "\ufeff"))
	if raw == "" || len(raw) > mcpImportMax {
		return nil, errors.New("请选择或粘贴有效的 MCP 配置")
	}
	if strings.HasPrefix(raw, "#") || strings.HasPrefix(raw, "---") {
		for _, ext := range []string{".toml", ".yaml"} {
			if doc, e := decodeMCPConfig([]byte(raw), ext); e == nil {
				return doc, nil
			}
		}
		return nil, invalidServer
	}
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "//") || strings.HasPrefix(raw, "/*") {
		return decodeMCPConfig([]byte(raw), ".json")
	}
	if strings.HasPrefix(raw, "[") {
		return decodeMCPConfig([]byte(raw), ".toml")
	}
	for _, key := range []string{"mcp_servers:", "mcpServers:", "mcp:", "servers:"} {
		if strings.HasPrefix(raw, key) {
			return decodeMCPConfig([]byte(raw), ".yaml")
		}
	}
	if strings.HasPrefix(raw, "https://") || strings.HasPrefix(raw, "http://") {
		return M{"url": raw}, nil
	}
	parser := shellwords.NewParser()
	parser.ParseEnv = false
	parser.ParseBacktick = false
	args, e := parser.Parse(raw)
	if e != nil || len(args) == 0 || parser.Position >= 0 {
		return nil, invalidCommand
	}
	values := []any{}
	for _, s := range args[1:] {
		values = append(values, s)
	}
	return M{"command": args[0], "args": values}, nil
}

type importedServer struct {
	name, raw, program             string
	headers                        M
	legacy, oauth                  bool
	client, clientSecret, resource string
	scopes, allowed, disabled      []any
}

func (i importedServer) preview() M {
	target := i.program
	if target == "" {
		if uri, e := url.Parse(i.raw); e == nil {
			target = uri.Scheme + "://" + uri.Host
		}
	}
	return M{
		"name":        i.name,
		"local":       i.program != "",
		"program":     i.program,
		"target":      target,
		"turned_off":  true,
		"use_oauth":   i.oauth,
		"has_headers": len(i.headers) > 0,
		"has_secret":  i.clientSecret != "",
	}
}

func importNames(v any) ([]any, error) {
	if v == nil {
		return nil, nil
	}
	items, ok := v.([]any)
	if !ok || len(items) > 128 {
		return nil, noAccess
	}
	for _, item := range items {
		name, ok := item.(string)
		if !ok || name == "" || len(name) > 256 || strings.ContainsAny(name, "\r\n\x00") {
			return nil, noAccess
		}
	}
	return items, nil
}

func readImportedServer(name string, m M) (importedServer, error) {
	i := importedServer{name: strings.TrimSpace(name), headers: M{}}
	if m == nil {
		return i, invalidServer
	}
	kind := str(m, "type")
	i.raw = str(m, "url")
	if i.raw == "" {
		i.raw = str(m, "httpUrl")
	}
	if i.raw == "" {
		i.raw = str(m, "server_url")
	}
	if i.raw == "" {
		i.raw = str(m, "endpoint")
	}
	if m["command"] != nil || kind == "stdio" || kind == "local" {
		if i.raw != "" {
			return i, invalidCommand
		}
		command := str(m, "command")
		args := list(m["args"])
		if m["args"] != nil && args == nil {
			return i, invalidCommand
		}
		if parts := list(m["command"]); len(parts) > 0 {
			if m["args"] != nil {
				return i, invalidCommand
			}
			command, _ = parts[0].(string)
			args = parts[1:]
		}
		if command == "" {
			return i, invalidCommand
		}
		if !filepath.IsAbs(command) {
			if filepath.Base(command) != command || strings.ContainsAny(command, "\\/") {
				return i, invalidCommand
			}
			found, e := exec.LookPath(command)
			if e != nil || !filepath.IsAbs(found) {
				return i, errors.New("未找到命令，请先安装程序或指定其绝对路径")
			}
			command = found
		}
		if args == nil {
			args = []any{}
		}
		spec, e := commandSpec(M{"command": command, "arguments": args})
		if e != nil {
			return i, e
		}
		i.raw = stdioPrefix + base64.RawURLEncoding.EncodeToString([]byte(encode(spec)))
		i.program = command
		if i.name == "" {
			i.name = filepath.Base(command)
		}
	} else {
		if !safeMCPEndpoint(i.raw) {
			return i, invalidServer
		}
		u, _ := url.Parse(i.raw)
		if i.name == "" {
			i.name = u.Hostname()
		}
		i.legacy = kind == "sse" || m["legacy_sse"] == true
		i.oauth = m["use_oauth"] == true || m["oauth"] == true || len(obj(m["oauth"])) > 0
		i.client = str(m, "oauth_client_id")
		if i.client == "" {
			i.client = str(obj(m["oauth"]), "clientId")
		}
		i.clientSecret = str(m, "oauth_client_secret")
		if i.clientSecret == "" {
			i.clientSecret = str(obj(m["oauth"]), "clientSecret")
		}
		i.resource = str(m, "oauth_resource")
	}
	if i.name == "" || len(i.name) > 256 || strings.ContainsAny(i.name, "\r\n\x00") {
		return i, invalidServer
	}
	if i.clientSecret != "" && (!i.oauth || i.client == "") {
		return i, errors.New("客户端密钥需要配套的 OAuth 客户端 ID")
	}
	for _, key := range []string{"headers", "http_headers", "httpHeaders", "env", "environment"} {
		if m[key] == nil {
			continue
		}
		if _, ok := m[key].(M); !ok || ((key == "env" || key == "environment") != (i.program != "")) {
			return i, errors.New("请检查请求头或环境变量格式")
		}
		for k, v := range obj(m[key]) {
			value, ok := v.(string)
			if !ok || strings.Contains(value, "${") {
				return i, errors.New("请将环境变量占位符替换为实际值后再导入")
			}
			i.headers[k] = value
		}
	}
	if m["bearer_token_env_var"] != nil || m["env_http_headers"] != nil || m["env_vars"] != nil {
		return i, errors.New("请手动配置引用环境变量的凭据，导入时不会读取进程环境")
	}
	if _, e := checkEndpoint(i.raw, i.headers); e != nil {
		return i, e
	}
	var err error
	if i.allowed, err = importNames(m["allowed_tools"]); err != nil {
		return i, err
	}
	if i.allowed == nil {
		if i.allowed, err = importNames(m["enabled_tools"]); err != nil {
			return i, err
		}
	}
	if i.disabled, err = importNames(m["disabled_tools"]); err != nil {
		return i, err
	}
	if i.scopes, err = importNames(m["oauth_scopes"]); err != nil {
		return i, err
	}
	return i, nil
}

func importedServers(config M) ([]importedServer, []M) {
	var raw M
	for _, key := range []string{"mcpServers", "mcp_servers", "servers", "mcp"} {
		if dict, ok := config[key].(M); ok {
			raw = dict
			break
		}
	}
	if raw == nil &&
		(config["command"] != nil || config["url"] != nil || config["httpUrl"] != nil || config["server_url"] != nil || config["endpoint"] != nil) {
		raw = M{str(config, "name"): config}
	}
	if len(raw) == 0 || len(raw) > 128 {
		return nil, []M{{"message": "没有可识别的 MCP 服务器，单次最多 128 项"}}
	}
	items := []importedServer{}
	failures := []M{}
	for _, k := range slices.Sorted(maps.Keys(raw)) {
		item, err := readImportedServer(k, obj(raw[k]))
		if err != nil {
			failures = append(failures, M{"message": k + " · " + err.Error()})
			continue
		}
		items = append(items, item)
	}
	return items, failures
}

func (s *Service) importConnector(r *http.Request, path string, m M) (any, error) {
	if r.Method != "POST" || !s.owner() || s.member != nil || !s.cfg.Tools ||
		r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	var config M
	var err error
	if strings.HasPrefix(path, "import/local") {
		if location(r.Context()).Remote || m["confirmed"] != true {
			return nil, noAccess
		}
		previews, warnings := []M{}, []M{}
		existing, err := rows(s.db, "SELECT config AS value_json FROM bq_connectors WHERE id LIKE 'bqm-%' ORDER BY id")
		if err != nil {
			return nil, err
		}
		for _, file := range localMCPConfigs() {
			if path != "import/local/scan" && file.key != str(m, "source") {
				continue
			}
			cfg, rev, e := file.read()
			if path == "import/local" || path == "import/local/token" {
				if e != nil || rev != str(m, "revision") {
					return nil, errors.New("配置文件已更改，请重新扫描")
				}
				config = cfg
				break
			}
			if e != nil {
				if !errors.Is(e, fs.ErrNotExist) {
					warnings = append(warnings, M{"message": file.app + " 的本地配置无法读取"})
				}
				continue
			}
			if cfg["mcpServers"] == nil && cfg["servers"] == nil && cfg["mcp_servers"] == nil && cfg["mcp"] == nil {
				continue
			}
			servers, issues := importedServers(cfg)
			for _, item := range servers {
				data := item.preview()
				data["revision"], data["app"], data["source"] = rev, file.app, file.key
				candidates := []M{}
				for _, stored := range existing {
					cfg := obj(stored["value"])
					if item.credentialMatch(cfg) {
						candidates = append(
							candidates,
							M{"server_id": cfg["id"], "name": cfg["display_name"], "if_updated_at": cfg["updated_at"]},
						)
					}
				}
				data["matches"] = candidates
				previews = append(previews, data)
			}
			warnings = append(warnings, issues...)
		}
		if path == "import/local/scan" {
			return M{"servers": previews, "warnings": warnings}, nil
		}
		if config == nil || len(list(m["names"])) == 0 {
			return nil, errors.New("请选择来自已扫描配置的服务器")
		}
	} else {
		config, err = mcpImportDocument(m)
		if err != nil {
			return nil, err
		}
	}
	servers, failures := importedServers(config)
	if path == "import/local/token" {
		return s.replaceImportedToken(r, servers, m)
	}
	if path == "parse" {
		out := []M{}
		for _, item := range servers {
			out = append(out, item.preview())
		}
		return M{"servers": out, "errors": failures}, nil
	}
	if m["confirmed"] != true {
		return nil, errors.New("请先核对并确认导入")
	}
	names, err := importNames(m["names"])
	if err != nil || names != nil && len(names) == 0 {
		return nil, noAccess
	}
	created, updated, skipped := []string{}, []string{}, []string{}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	for _, entry := range servers {
		if names != nil && !slices.Contains(names, any(entry.name)) {
			continue
		}
		var id string
		e = tx.QueryRow(`SELECT id FROM bq_connectors WHERE id LIKE 'bqm-%' AND lower(json_extract(config,'$.display_name'))=lower(?) ORDER BY rowid LIMIT 1`, entry.name).
			Scan(&id)
		switch {
		case errors.Is(e, sql.ErrNoRows):
			id = "bqm-" + randomID()
			created = append(created, id)
		case e != nil:
			return nil, e
		case m["replace"] != true:
			skipped = append(skipped, entry.name)
			continue
		default:
			previous, err := connector(tx, id)
			if err != nil || previous["builtin_id"] != nil {
				return nil, errors.New("不能用导入配置替换本地编辑器，请更改名称")
			}
			updated = append(updated, id)
		}
		if err = s.writeImportedConnector(tx, id, entry); err != nil {
			return nil, err
		}
	}
	if !s.owner() {
		return nil, noAccess
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, id := range updated {
		s.revoke(id)
	}
	return M{"created": created, "updated": updated, "skipped": skipped, "errors": failures}, nil
}

func (s *Service) writeImportedConnector(tx *sql.Tx, id string, i importedServer) error {
	if e := eraseConnectorSecret(tx, id); e != nil {
		return e
	}
	server := M{
		"display_name":     i.name,
		"id":               id,
		"url":              i.raw,
		"program":          i.program,
		"legacy_sse":       i.legacy,
		"is_enabled":       false,
		"updated_at":       randomID(),
		"tool_permissions": M{},
		"disabled_tools":   []any{},
		"tools":            []any{},
	}
	if i.allowed != nil {
		server["allowed_tools"] = i.allowed
	}
	if i.disabled != nil {
		server["disabled_tools"] = i.disabled
	}
	if e := s.setConnectorHeaders(tx, server, id, i.headers); e != nil {
		return e
	}
	if i.oauth {
		if e := s.applyConnectorAuth(tx, server, id, M{"use_oauth": true, "oauth_client_id": i.client, "oauth_client_secret": i.clientSecret, "oauth_resource": i.resource, "oauth_scopes": i.scopes}); e != nil {
			return e
		}
	}
	_, err := tx.Exec("INSERT OR REPLACE INTO bq_connectors VALUES(?,?)", id, encode(server))
	return err
}

func (i importedServer) credentialMatch(cfg M) bool {
	if i.oauth || i.program != "" || cfg["url"] != i.raw || cfg["use_oauth"] == true || cfg["builtin_id"] != nil ||
		i.legacy != (cfg["legacy_sse"] == true) {
		return false
	}
	return i.bearer() != ""
}
func (i importedServer) bearer() string {
	var auth string
	for key, v := range i.headers {
		if strings.EqualFold(key, "Authorization") {
			value, _ := v.(string)
			if auth != "" || !strings.HasPrefix(value, "Bearer ") ||
				strings.TrimSpace(strings.TrimPrefix(value, "Bearer ")) == "" {
				return ""
			}
			auth = value
		}
	}
	return auth
}
func (s *Service) replaceImportedToken(r *http.Request, servers []importedServer, m M) (M, error) {
	if len(list(m["names"])) != 1 || str(m, "if_updated_at") == "" || m["confirmed"] != true ||
		location(r.Context()).Remote {
		return nil, noAccess
	}
	id := str(m, "server_id")
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cfg, e := connector(tx, id)
	if e != nil || cfg["updated_at"] != m["if_updated_at"] || !strings.HasPrefix(id, "bqm-") {
		return nil, noAccess
	}
	var token string
	for _, item := range servers {
		if item.name == list(m["names"])[0] && item.credentialMatch(cfg) {
			if token != "" {
				return nil, noAccess
			}
			token = item.bearer()
		}
	}
	if token == "" {
		return nil, errors.New("没有与原地址一致的 Bearer 令牌")
	}
	h, e := s.headers(tx, id)
	if e != nil {
		return nil, e
	}
	for key := range h {
		if strings.EqualFold(key, "Authorization") {
			delete(h, key)
		}
	}
	h["Authorization"] = token
	if e = s.setConnectorHeaders(tx, cfg, id, h); e != nil {
		return nil, e
	}
	cfg["is_enabled"], cfg["updated_at"] = false, randomID()
	if _, e = tx.Exec("UPDATE bq_connectors SET config=? WHERE id=?", encode(cfg), id); e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke(id)
	return M{"ok": true}, nil
}
