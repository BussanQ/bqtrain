package native

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"bqtrain/internal/studio"
)

// Same owner workspace and columns used by Studio. Never replace an existing
// table. Studio remains responsible for its additional migrations and indexes.
const schema = `
CREATE TABLE IF NOT EXISTS bq_download_history(job TEXT PRIMARY KEY,generation INTEGER NOT NULL,details TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS app_settings(key TEXT PRIMARY KEY,value_json TEXT NOT NULL,updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS chat_settings(key TEXT PRIMARY KEY,value_json TEXT NOT NULL,updated_at TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS scan_folders(id INTEGER PRIMARY KEY AUTOINCREMENT,path TEXT NOT NULL UNIQUE,created_at TEXT NOT NULL,recursive INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS chat_projects(id TEXT PRIMARY KEY,name TEXT NOT NULL,instructions TEXT,mcp_server_ids TEXT,root_path TEXT,archived INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS chat_threads(id TEXT PRIMARY KEY,title TEXT NOT NULL,model_type TEXT NOT NULL,model_id TEXT,model_gguf_variant TEXT,pair_id TEXT,project_id TEXT REFERENCES chat_projects(id) ON DELETE CASCADE,archived INTEGER NOT NULL DEFAULT 0,created_at INTEGER NOT NULL,updated_at INTEGER,openai_code_exec_container_id TEXT,anthropic_code_exec_container_id TEXT,forked_from_thread_id TEXT,forked_from_message_id TEXT,fork_boundary_message_id TEXT,fork_title_base TEXT,settings_json TEXT,modified_at INTEGER,scheduled_task_id TEXT);
CREATE TABLE IF NOT EXISTS chat_messages(id TEXT PRIMARY KEY,thread_id TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,parent_id TEXT,role TEXT NOT NULL,content_json TEXT NOT NULL,attachments_json TEXT,metadata_json TEXT,created_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS bq_messages_thread ON chat_messages(thread_id,created_at);
CREATE TABLE IF NOT EXISTS credential_secrets(credential_kind TEXT NOT NULL,scope_id TEXT NOT NULL,format_version INTEGER NOT NULL,nonce BLOB NOT NULL,ciphertext BLOB NOT NULL,created_at TEXT NOT NULL,updated_at TEXT NOT NULL,PRIMARY KEY(credential_kind,scope_id)) WITHOUT ROWID;
`

func (s *Service) get(k string, fallback any) any {
	var raw string
	var v any
	if s.db.QueryRow("SELECT value_json FROM app_settings WHERE key=?", k).Scan(&raw) == nil && json.Unmarshal([]byte(raw), &v) == nil && v != nil {
		return v
	}
	return fallback
}

func (s *Service) set(k string, v any) error {
	_, e := s.db.Exec("INSERT INTO app_settings(key,value_json,updated_at) VALUES(?,?,datetime('now')) ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at", k, encode(v))
	return e
}

func (s *Service) source() string {
	if s.get("hub_source", nil) == "modelscope" {
		return "modelscope"
	}
	return "huggingface"
}

func (s *Service) endpoint() string {
	ep, _ := s.get("hub_hf_endpoint", "").(string)
	if ep == "" {
		ep = "https://huggingface.co"
	}
	return strings.TrimRight(ep, "/")
}

func (s *Service) token(save string) (string, error) {
	if save == "" {
		return s.secret(s.db, "hf_token", "default", "")
	}
	tx, e := s.db.Begin()
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	if _, e = s.secret(tx, "hf_token", "default", save); e != nil {
		return "", e
	}
	if _, e = tx.Exec(`INSERT OR REPLACE INTO app_settings(key,value_json,updated_at) VALUES('bq_hf_token_endpoint',COALESCE((SELECT NULLIF(value_json,'""') FROM app_settings WHERE key='hub_hf_endpoint'),'"https://huggingface.co"'),datetime('now'))`); e != nil {
		return "", e
	}
	return save, tx.Commit()
}

type secretStore interface {
	writer
	QueryRow(string, ...any) *sql.Row
}

func (s *Service) secret(store secretStore, kind, scope, save string) (string, error) {
	var nonce, data []byte
	if save == "" {
		e := store.QueryRow("SELECT nonce,ciphertext FROM credential_secrets WHERE credential_kind=? AND scope_id=? AND format_version=1", kind, scope).Scan(&nonce, &data)
		if e == sql.ErrNoRows {
			return "", nil
		}
		if e != nil {
			return "", e
		}
	}
	path := filepath.Join(s.root, "studio", "auth", "auth.db")
	if save == "" {
		if _, e := os.Stat(path); e != nil {
			return "", e
		}
	}
	db, e := openDB(path)
	if e != nil {
		return "", e
	}
	defer db.Close()
	if save != "" {
		if _, e = db.Exec("CREATE TABLE IF NOT EXISTS app_secrets(key TEXT PRIMARY KEY,value TEXT NOT NULL)"); e != nil {
			return "", e
		}
		key := make([]byte, 32)
		rand.Read(key)
		if _, e = db.Exec("INSERT OR IGNORE INTO app_secrets VALUES('credential_encryption_key_v1',?)", hex.EncodeToString(key)); e != nil {
			return "", e
		}
	}
	var raw string
	if e = db.QueryRow("SELECT value FROM app_secrets WHERE key='credential_encryption_key_v1'").Scan(&raw); e != nil {
		return "", e
	}
	key, e := hex.DecodeString(raw)
	if e != nil {
		return "", e
	}
	block, e := aes.NewCipher(key)
	if e != nil {
		return "", e
	}
	a, e := cipher.NewGCM(block)
	if e != nil {
		return "", e
	}
	aad := []byte("unsloth-studio-credential\x00" + kind + "\x00" + scope)
	if save == "" {
		if len(nonce) != a.NonceSize() {
			return "", errors.New("令牌格式错误")
		}
		b, e := a.Open(nil, nonce, data, aad)
		return string(b), e
	}
	nonce = make([]byte, a.NonceSize())
	rand.Read(nonce)
	data = a.Seal(nil, nonce, []byte(save), aad)
	_, e = store.Exec("INSERT OR REPLACE INTO credential_secrets VALUES(?,?,1,?,?,datetime('now'),datetime('now'))", kind, scope, nonce, data)
	return save, e
}

const overrides = "openai_api_auto_switch_overrides"

// Resolve the same local and variant preferences for inventory, launch
// and scheduling. A scheduler transaction must not query s.db again.
func resolveOverride(all M, id, q, repo string) (M, string) {
	keys := []string{id + ":" + q, id}
	if filepath.IsAbs(id) {
		if gguf(id) && q == "" {
			q = quant(id)
			keys = append(keys, id+":"+q)
		}
		if repo != "" {
			if snap := snapshotRoot(join(id, "config.json")); snap != "" {
				keys = append(keys, snap+":"+q, snap)
			}
			keys = append(keys, repo+":"+q, repo)
		}
	}
	for _, k := range keys {
		if v, ok := all[k].(M); ok {
			return v, k
		}
	}
	return M{}, ""
}

func (s *Service) override(id, q string) (M, string) {
	all := obj(s.get(overrides, nil))
	if v, k := resolveOverride(all, id, q, ""); k != "" || !filepath.IsAbs(id) || len(all) == 0 {
		return v, k
	}
	for _, w := range s.inventory() {
		if id == w.path && w.repo != "" {
			return resolveOverride(all, id, q, w.repo)
		}
	}
	return M{}, ""
}

func (s *Service) settings(r *http.Request, p string, m M, c *studio.Client) (any, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if c != nil && p != "settings/multi-model" && p != "settings/openai-auto-switch/overrides" && p != "settings/hub" && p != "settings/hub/source" && p != "settings/hugging-face-token" && p != "settings/download-transport" && p != "settings/download-speed-limit" && p != "settings/llama-cpp-path" {
		return nil, pass
	}
	put := r.Method == "PUT"
	var key, field string
	var def any
	switch p {
	case "settings/hugging-face-token":
		if r.Method == "DELETE" {
			_, e := s.db.Exec("DELETE FROM credential_secrets WHERE credential_kind='hf_token' AND scope_id='default'")
			return M{"has_token": false}, e
		}
		v := strings.TrimSpace(str(m, "token"))
		if put && (v == "" || strings.ContainsAny(v, " \r\n\t")) {
			return nil, errors.New("无效令牌")
		}
		if !put {
			v = ""
		}
		t, e := s.token(v)
		return M{"has_token": t != ""}, e
	case "settings/hub":
		if put {
			ep := strings.TrimRight(str(m, "hf_endpoint"), "/")
			mirror := strings.TrimRight(str(m, "fallback_endpoint"), "/")
			if !validHubEndpoint(ep) || !validHubEndpoint(mirror) {
				return nil, errors.New("镜像需使用可信 HTTPS 地址")
			}
			if e := s.set("hub_hf_endpoint", ep); e != nil {
				return nil, e
			}
			if _, ok := m["fallback_endpoint"]; ok {
				if e := s.set("bq_fallback_endpoint", mirror); e != nil {
					return nil, e
				}
			}
			if e := s.set("hub_datasets_server_follows_endpoint", m["datasets_server_follows_endpoint"]); e != nil {
				return nil, e
			}
		}
		return M{
			"fallback_endpoint":                s.get("bq_fallback_endpoint", ""),
			"hf_endpoint":                      s.get("hub_hf_endpoint", ""),
			"active_source":                    s.source(),
			"source":                           s.source(),
			"datasets_server_follows_endpoint": s.get("hub_datasets_server_follows_endpoint", false),
		}, nil
	case "settings/hub/source":
		if put && (m["source"] == "huggingface" || m["source"] == "modelscope") {
			return m, s.set("hub_source", m["source"])
		}
		return nil, pass
	case "settings/openai-auto-switch/overrides":
		if put {
			all := obj(s.get(overrides, nil))
			k := str(m, "model_id")
			if m["remove"] == true {
				delete(all, k)
			} else {
				delete(m, "model_id")
				all[k] = m
			}
			if e := s.set(overrides, all); e != nil {
				return nil, e
			}
		}
		q := r.URL.Query()
		v, k := s.override(q.Get("model_id"), q.Get("gguf_variant"))
		return M{"resolved": v, "resolved_key": k, "overrides": s.get(overrides, M{})}, nil
	case "settings/first-token-timeout":
		if put {
			v, ok := m["minutes"].(float64)
			if !ok || v != float64(int(v)) || v < 0 || v > 10080 {
				return nil, errors.New("首个令牌等待时间应在 0 到 10080 分钟内")
			}
			if err := s.set("first_token_timeout_minutes", v); err != nil {
				return nil, err
			}
		}
		return M{"minutes": s.get("first_token_timeout_minutes", 20), "max_minutes": 10080}, nil
	case "settings/model-memory":
		out := M{"mlock_applicable": true}
		for _, f := range []string{"keep_resident", "no_ram_reserve"} {
			if put {
				if e := s.set("model_memory_"+f, m[f]); e != nil {
					return nil, e
				}
			}
			out[f] = s.get("model_memory_"+f, false)
		}
		return out, nil
	case "settings/vram-budget":
		key, field, def = "vram_budget_fraction", "fraction", 0.9
	case "settings/multi-model":
		key, field, def = "multi_model_mode", "mode", "off"
		if put {
			if m["mode"] != "off" && m["mode"] != "always" && m["mode"] != "fit" {
				return nil, errors.New("不支持的多模型设置")
			}
			if m["mode"] == "off" {
				s.mu.Lock()
				if s.loading != nil || len(s.active) > 0 {
					s.mu.Unlock()
					return nil, errors.New("请等待加载和推理结束")
				}
				if len(s.models) > 1 {
					for _, extra := range s.models[1:] {
						extra.stop()
					}
				}
				s.mu.Unlock()
			}
		}
	case "settings/pinned-models":
		key, field, def = "model_picker_pinned", "pinned", []string{}
	case "settings/download-transport":
		if put && m["mode"] == "xet" {
			return nil, errors.New("本机不支持原生 Xet 协议，请选择 HTTP 或自动")
		}
		key, field, def = "download_transport_mode", "mode", "auto"
	case "settings/download-speed-limit":
		if put && m["mbps"] != nil {
			if n, ok := m["mbps"].(float64); !ok || n < 0 || n > 0 && n < 0.001 {
				return nil, errors.New("限速至少为 0.001 Mbps，0 表示不限")
			}
		}
		key, field = "download_speed_limit_mbps", "mbps"
	case "settings/llama-cpp-path":
		key, field, def = "custom_llama_cpp_path", "path", ""
	case "settings/hugging-face-cache":
		key, field, def = "hugging_face_cache_home", "cache_home", ""
	case "settings/projects-home":
		if put {
			r.Header.Set("X-BQ-Studio", "1")
			return nil, pass
		}
		return M{"projects_home": s.get("projects_home", "")}, nil
	default:
		return nil, pass
	}
	if put {
		if v := str(m, field); v != "" && (field == "path" || field == "cache_home") {
			if info, e := os.Stat(v); !filepath.IsAbs(v) || e != nil || !info.IsDir() {
				return nil, errors.New("请选择已有绝对目录")
			}
			if field == "path" {
				if e := (studio.Config{LlamaDir: v}).Validate(); e != nil {
					return nil, e
				}
			}
		}
		if field == "cache_home" {
			if old, _ := s.get(key, "").(string); filepath.IsAbs(old) && old != str(m, field) {
				history := list(s.get("hugging_face_cache_history", nil))
				known := false
				for _, item := range history {
					if item == old {
						known = true
						break
					}
				}
				if !known {
					if err := s.set("hugging_face_cache_history", append(history, old)); err != nil {
						return nil, err
					}
				}
			}
			s.invalidate()
		}
		if e := s.set(key, m[field]); e != nil {
			return nil, e
		}
	}
	out := M{field: s.get(key, def)}
	if field == "fraction" {
		out["default_fraction"] = def
		out["min_fraction"] = 0.1
		out["max_fraction"] = 1
		out["is_stored"] = s.get(key, nil) != nil
	}
	if key == "download_transport_mode" {
		out["native_models"] = true
		out["xet_available"] = false
		out["auto_resolves_to"] = "http"
		out["xet_unavailable_reason"] = "本机通过 HTTP 下载，包括 Xet 托管文件，不使用原生 Xet 加速。"
	}
	return out, nil
}

// These lists are fetched while opening chat. Read only non-secret metadata;
// knowledge bases and MCP execution still require Studio.
func (s *Service) catalogResources(p string) (any, error) {
	query := func(q string) ([]M, error) {
		v, e := rows(s.db, q)
		if e != nil && strings.Contains(e.Error(), "no such table") {
			return []M{}, nil
		}
		return v, e
	}
	switch p {
	case "mcp/servers/":
		return query("SELECT id,display_name,is_enabled FROM mcp_servers")
	case "rag/knowledge-bases":
		path := join(s.root, "studio/rag/rag.db")
		if _, e := os.Stat(path); os.IsNotExist(e) {
			return M{"knowledgeBases": []M{}}, nil
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
		db, e := sql.Open("sqlite3", u.String()+"?mode=ro&_busy_timeout=1000")
		if e != nil {
			return nil, e
		}
		defer db.Close()
		v, e := rows(db, "SELECT k.id,k.name,count(d.id) documentCount,count(CASE WHEN d.num_chunks>0 THEN 1 END) indexedCount FROM knowledge_bases k LEFT JOIN documents d ON k.id=d.kb_id GROUP BY k.id")
		return M{"knowledgeBases": v}, e

	}
	return nil, pass
}
