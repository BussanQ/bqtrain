package native

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

type reader interface {
	Query(string, ...any) (*sql.Rows, error)
}

func rows(db reader, query string, args ...any) ([]M, error) {
	data, e := db.Query(query, args...)
	if e != nil {
		return nil, e
	}
	defer data.Close()
	fields, e := data.Columns()
	if e != nil {
		return nil, e
	}
	result := []M{}
	for data.Next() {
		row := M{}
		v := make([]any, len(fields))
		dst := make([]any, len(v))
		for i := range v {
			dst[i] = &v[i]
		}
		if e = data.Scan(dst...); e != nil {
			return nil, e
		}
		for i, key := range fields {
			value := v[i]
			if name, ok := strings.CutSuffix(key, "_json"); ok {
				key = name
				if raw, ok := value.(string); ok {
					if e = json.Unmarshal([]byte(raw), &value); e != nil {
						return nil, e
					}
				}
			}
			if key == "archived" || key == "is_enabled" || key == "request_usage" || key == "remote_tools_only" {
				value = value == int64(1)
			}
			row[key] = value
		}
		result = append(result, row)
	}
	return result, data.Err()
}

func one(db reader, query string, args ...any) (M, error) {
	v, e := rows(db, query, args...)
	if e != nil {
		return nil, e
	}
	if len(v) == 0 {
		return nil, errors.New("记录不存在")
	}
	return v[0], nil
}

const threads = "SELECT id,title,sleep_until sleepUntil,model_type modelType,model_id modelId,model_gguf_variant modelGgufVariant,pair_id pairId,project_id projectId,archived,created_at createdAt,updated_at updatedAt,settings_json,modified_at modifiedAt,forked_from_thread_id forkedFromThreadId FROM chat_threads"
const messageRows = "SELECT id,thread_id threadId,parent_id parentId,role,content_json,attachments_json,metadata_json,created_at createdAt FROM chat_messages"
const messages = messageRows + " WHERE thread_id=?"
const ordered = " ORDER BY created_at,rowid"

type writer interface {
	Exec(string, ...any) (sql.Result, error)
}

func putMessage(db writer, m M) error {
	if str(m, "id") == "" || str(m, "threadId") == "" || str(m, "role") == "" {
		return errors.New("消息缺少标识")
	}
	result, e := db.Exec(`INSERT INTO chat_messages(id,thread_id,parent_id,role,content_json,attachments_json,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET content_json=excluded.content_json,metadata_json=excluded.metadata_json,attachments_json=excluded.attachments_json
 WHERE thread_id=excluded.thread_id AND role=excluded.role`, m["id"], m["threadId"], m["parentId"], m["role"], encode(m["content"]), encode(m["attachments"]), encode(m["metadata"]), m["createdAt"])
	if e != nil {
		return e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("消息标识冲突")
	}
	return nil
}

func putThread(db writer, m M) error {
	_, e := db.Exec(`INSERT INTO chat_threads(id,title,model_type,model_id,model_gguf_variant,pair_id,project_id,archived,created_at,updated_at,settings_json,modified_at,forked_from_thread_id,sleep_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, m["id"], m["title"], m["modelType"], m["modelId"], m["modelGgufVariant"], m["pairId"], m["projectId"], m["archived"] == true, m["createdAt"], m["updatedAt"], encode(m["settings"]), now(), m["forkedFromThreadId"], m["sleepUntil"])
	return e
}

func (s *Service) history(r *http.Request, p string, m M) (any, error) {
	method := r.Method
	if v := m["sleepUntil"]; v != nil {
		n, ok := v.(float64)
		if !ok || n < 0 || n > 9007199254740991 || n != float64(int64(n)) {
			return nil, errors.New("唤醒时间无效")
		}
	}
	switch p {
	case "chat/project-folder-access":
		if method != "GET" || !s.owner() {
			return nil, pass
		}
		return M{"serverPath": false}, nil
	case "chat/agents-md":
		if method != "GET" || !s.owner() || r.URL.Query().Get("project_id") == "" {
			return nil, pass
		}
		return s.projectInstructions(r.URL.Query().Get("project_id"))
	case "chat/settings":
		if method != "GET" && method != "PUT" {
			return nil, pass
		}
		if method == "PUT" {
			tx, e := s.db.Begin()
			if e != nil {
				return nil, e
			}
			defer tx.Rollback()
			for k, v := range m {
				if _, e = tx.Exec("INSERT OR REPLACE INTO chat_settings(key,value_json,updated_at) VALUES(?,?,datetime('now'))", k, encode(v)); e != nil {
					return nil, e
				}
			}
			if e = tx.Commit(); e != nil {
				return nil, e
			}
		}
		entries, e := rows(s.db, "SELECT key,value_json FROM chat_settings")
		out := M{}
		for _, entry := range entries {
			out[str(entry, "key")] = entry["value"]
		}
		return M{"settings": out}, e
	case "chat/messages:batch":
		out := M{}
		for _, id := range list(m["threadIds"]) {
			if key, ok := id.(string); ok {
				v, e := rows(s.db, messages+ordered, key)
				if e != nil {
					return nil, e
				}
				out[key] = v
			}
		}
		return M{"messagesByThreadId": out}, nil
	case "chat/threads":
		switch method {
		case "GET":
			pair := r.URL.Query().Get("pair_id")
			v, e := rows(s.db, threads+" WHERE (?='' OR pair_id=?) ORDER BY updated_at DESC", pair, pair)
			return M{"threads": v}, e
		case "DELETE":
			tx, e := s.db.Begin()
			if e != nil {
				return nil, e
			}
			defer tx.Rollback()
			for _, id := range list(m["ids"]) {
				if _, e = tx.Exec("DELETE FROM chat_threads WHERE id=?", id); e != nil {
					return nil, e
				}
			}
			if e = tx.Commit(); e != nil {
				return nil, e
			}
			for _, value := range list(m["ids"]) {
				if id, ok := value.(string); ok {
					s.revoke("threads/" + id)
				}
			}
			return M{"deleted": len(list(m["ids"]))}, nil
		case "POST":
			if str(m, "id") == "" {
				return nil, errors.New("缺少对话 ID")
			}
			return m, putThread(s.db, m)
		}
	}
	if !strings.HasPrefix(p, "chat/threads/") {
		return nil, pass
	}
	fields := strings.Split(strings.TrimPrefix(p, "chat/threads/"), "/")
	id := fields[0]
	switch {
	case len(fields) == 1:
		if method != "GET" && method != "PATCH" {
			return nil, pass
		}
		if method == "PATCH" {
			tx, e := s.db.Begin()
			if e != nil {
				return nil, e
			}
			defer tx.Rollback()
			old, e := one(tx, threads+" WHERE id=?", id)
			if e != nil {
				return nil, e
			}
			previousProject := str(old, "projectId")
			for k, v := range m {
				if k == "settingsPatch" {
					settings := obj(old["settings"])
					for f, value := range obj(v) {
						settings[f] = value
					}
					old["settings"] = settings
				} else {
					old[k] = v
				}
			}
			_, e = tx.Exec("UPDATE chat_threads SET title=?,model_type=?,model_id=?,model_gguf_variant=?,project_id=?,archived=?,updated_at=?,settings_json=?,modified_at=?,sleep_until=? WHERE id=?", old["title"], old["modelType"], old["modelId"], old["modelGgufVariant"], old["projectId"], old["archived"], old["updatedAt"], encode(old["settings"]), now(), old["sleepUntil"], id)
			if e != nil {
				return nil, e
			}
			if e = tx.Commit(); e != nil {
				return nil, e
			}
			if previousProject != str(old, "projectId") {
				s.revoke("threads/" + id)
			}
		}
		return one(s.db, threads+" WHERE id=?", id)
	case fields[1] == "messages" && len(fields) == 2 && method == "GET":
		data, e := rows(s.db, messages+ordered, id)
		return M{"messages": data}, e
	case fields[1] == "messages" && len(fields) == 3 && (method == "GET" || method == "PUT"):
		if method == "PUT" {
			if m["id"] != fields[2] || m["threadId"] != id {
				return nil, errors.New("消息路径不匹配")
			}
			if e := putMessage(s.db, m); e != nil {
				return nil, e
			}
		}
		return one(s.db, messages+" AND id=?", id, fields[2])
	case fields[1] == "fork" && method == "POST":
		tx, e := s.db.Begin()
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		old, e := one(tx, threads+" WHERE id=?", id)
		if e != nil {
			return nil, e
		}
		old["forkedFromThreadId"] = id
		old["id"] = m["newThreadId"]
		old["pairId"] = nil
		old["sleepUntil"] = nil
		old["title"] = str(old, "title") + " · 分支"
		old["createdAt"] = now()
		old["updatedAt"] = now()
		if e = putThread(tx, old); e != nil {
			return nil, e
		}
		// Old imports have no parent links. Reconstruct the linear prefix
		// only when the whole thread is flat, never include a sibling branch.
		entries, e := rows(tx, messages+ordered, id)
		if e != nil {
			return nil, e
		}
		flat := true
		byID := map[string]M{}
		for _, msg := range entries {
			byID[str(msg, "id")] = msg
			if str(msg, "parentId") != "" {
				flat = false
			}
		}
		if flat {
			for i := 1; i < len(entries); i++ {
				entries[i]["parentId"] = entries[i-1]["id"]
			}
		}
		if byID[str(m, "messageId")] == nil {
			return nil, errors.New("分支起点不存在")
		}
		chain := []M{}
		seen := map[string]bool{}
		for k := str(m, "messageId"); k != ""; {
			if seen[k] {
				return nil, errors.New("消息链异常")
			}
			seen[k] = true
			msg := byID[k]
			if msg == nil {
				return nil, errors.New("消息链不完整")
			}
			chain = append(chain, msg)
			k = str(msg, "parentId")
		}
		var parent any
		for i := len(chain) - 1; i >= 0; i-- {
			msg := chain[i]
			msg["parentId"] = parent
			msg["id"] = randomID()
			msg["threadId"] = old["id"]
			parent = msg["id"]
			if e = putMessage(tx, msg); e != nil {
				return nil, e
			}
		}
		return M{"thread": old}, tx.Commit()
	}
	return nil, pass
}
