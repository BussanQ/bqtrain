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

const threads = "SELECT id,title,sleep_until sleepUntil,model_type modelType,model_id modelId,model_gguf_variant modelGgufVariant,pair_id pairId,project_id projectId,archived,created_at createdAt,updated_at updatedAt,settings_json,modified_at modifiedAt,forked_from_thread_id forkedFromThreadId,forked_from_message_id forkedFromMessageId,fork_boundary_message_id forkBoundaryMessageId FROM chat_threads"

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
	result, e := db.Exec(
		`INSERT INTO chat_messages(id,thread_id,parent_id,role,content_json,attachments_json,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT(id) DO UPDATE SET content_json=excluded.content_json,metadata_json=excluded.metadata_json,attachments_json=excluded.attachments_json
 WHERE thread_id=excluded.thread_id AND role=excluded.role`,
		m["id"],
		m["threadId"],
		m["parentId"],
		m["role"],
		encode(m["content"]),
		encode(m["attachments"]),
		encode(m["metadata"]),
		m["createdAt"],
	)
	if e != nil {
		return e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return errors.New("消息标识冲突")
	}
	return nil
}

func putThread(db writer, m M) error {
	_, e := db.Exec(
		`INSERT INTO chat_threads(id,title,model_type,model_id,model_gguf_variant,pair_id,project_id,archived,created_at,updated_at,settings_json,modified_at,forked_from_thread_id,sleep_until) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		m["id"],
		m["title"],
		m["modelType"],
		m["modelId"],
		m["modelGgufVariant"],
		m["pairId"],
		m["projectId"],
		m["archived"] == true,
		m["createdAt"],
		m["updatedAt"],
		encode(m["settings"]),
		now(),
		m["forkedFromThreadId"],
		m["sleepUntil"],
	)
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
	case "chat/project-attachments":
		return s.sharedAttachments(r, m)
	case "chat/project-folders":
		return s.projectGroups(r, m)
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
	case "chat/bookmarks":
		return s.bookmark(r, "", m)
	case "chat/compose":
		return s.compose(r, m)
	case "chat/context":
		return s.chatContext(r, m)
	case "chat/settings":
		return s.chatSettings(r, m)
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
		case "PATCH":
			return s.bulkChats(r.Context(), m)
		case "GET":
			pair := r.URL.Query().Get("pair_id")
			v, e := rows(s.db, threads+" WHERE (?='' OR pair_id=?) ORDER BY updated_at DESC", pair, pair)
			if e == nil {
				seen, err := rows(s.db, "SELECT thread,seen FROM bq_thread_reads")
				if err != nil {
					return nil, err
				}
				reads := map[string]int{}
				for _, a := range seen {
					reads[str(a, "thread")] = num(a, "seen")
				}
				pending, err := rows(s.db, "SELECT thread FROM bq_prompt_queue WHERE json_array_length(items)>0")
				if err != nil {
					return nil, err
				}
				attention := map[string]bool{}
				for _, queue := range pending {
					attention[str(queue, "thread")] = true
				}
				s.mu.Lock()
				jobs := make([]*run, 0, len(s.runs))
				for _, job := range s.runs {
					jobs = append(jobs, job)
				}
				s.mu.Unlock()
				for _, job := range jobs {
					job.mu.Lock()
					if job.status == "running" {
						attention[job.thread] = true
					}
					job.mu.Unlock()
				}
				for _, item := range v {
					item["pending"] = attention[str(item, "id")]
					stamp, visited := reads[str(item, "id")]
					item["unread"] = visited && stamp < max(num(item, "updatedAt"), num(item, "createdAt"))
				}
			}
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
			if len(list(m["ids"])) > 0 {
				_, _ = s.cleanSlots(true)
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
			// Only a committed fork can create a link to another conversation.
			delete(m, "forkedFromThreadId")
			delete(m, "forkedFromMessageId")
			delete(m, "forkBoundaryMessageId")
			if e := s.initialChatTitle(m); e != nil {
				return nil, e
			}
			if raw, ok := m["initialMessages"]; ok {
				// A temporary chat enters history as one transaction. Never
				// expose an empty thread or overwrite an existing branch.
				delete(m, "initialMessages")
				if !s.owner() || m["ephemeral"] == true || m["pairId"] != nil || m["projectId"] != nil ||
					str(m, "modelType") != "base" && str(m, "modelType") != "lora" {
					return nil, errors.New("只能保存普通临时对话")
				}
				return s.addHistoryMessages(r, str(m, "id"), M{"messages": raw}, m)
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
			if target, changing := m["projectId"]; changing {
				move := M{"ids": []any{id}, "action": "move", "projectId": target}
				if title, rename := m["title"]; rename {
					move["title"] = title
				}
				if len(move) != len(m)+2 {
					return nil, errors.New("请单独修改对话所属项目")
				}
				if _, e := s.bulkChats(r.Context(), move); e != nil {
					return nil, e
				}
				return one(s.db, threads+" WHERE id=?", id)
			}
			tx, e := s.db.Begin()
			if e != nil {
				return nil, e
			}
			defer tx.Rollback()
			old, e := one(tx, threads+" WHERE id=?", id)
			if e != nil {
				return nil, e
			}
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
			_, e = tx.Exec(
				"UPDATE chat_threads SET title=?,model_type=?,model_id=?,model_gguf_variant=?,project_id=?,archived=?,updated_at=?,settings_json=?,modified_at=?,sleep_until=? WHERE id=?",
				old["title"],
				old["modelType"],
				old["modelId"],
				old["modelGgufVariant"],
				old["projectId"],
				old["archived"],
				old["updatedAt"],
				encode(old["settings"]),
				now(),
				old["sleepUntil"],
				id,
			)
			if e != nil {
				return nil, e
			}
			if e = tx.Commit(); e != nil {
				return nil, e
			}
		}
		return one(s.db, threads+" WHERE id=?", id)
	case len(fields) == 2 && fields[1] == "code-runs":
		return s.codeRunsHTTP(r, id, m)
	case len(fields) == 2 && fields[1] == "plan":
		return s.chatPlanHTTP(r, id, m)
	case len(fields) >= 2 && fields[1] == "side-chats":
		return s.sideHTTP(r, id, fields[2:], m)
	case len(fields) == 2 && fields[1] == "read" && method == "PUT":
		return s.markThread(id, m)
	case len(fields) == 2 && fields[1] == "revise":
		return s.reviseReply(r, id, m)
	case len(fields) == 2 && fields[1] == "branch":
		return s.saveBranch(r, id, m)
	case len(fields) == 2 && fields[1] == "rewind":
		return s.rewindChat(r, id, m)
	case len(fields) == 2 && fields[1] == "files":
		return s.chatFiles(r, id)
	case len(fields) == 2 && fields[1] == "bookmark":
		return s.bookmark(r, id, m)
	case len(fields) == 2 && fields[1] == "compact":
		return s.compactChat(r, id, m)
	case len(fields) == 2 && fields[1] == "prompt-queue":
		return s.chatQueue(r, id, m)
	case fields[1] == "messages" && len(fields) == 2 && method == "PUT":
		return s.addHistoryMessages(r, id, m, nil)
	case fields[1] == "messages" && len(fields) == 2 && method == "GET":
		data, e := rows(s.db, messages+ordered, id)
		var tip, revert string
		_ = s.db.QueryRow("SELECT tip,COALESCE(json_extract(undo,'$.fingerprint'),'') FROM bq_chat_views WHERE thread=?", id).
			Scan(&tip, &revert)
		return M{"messages": data, "tip": tip, "undoRewind": revert}, e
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
	case fields[1] == "fork" && len(fields) == 2 && method == "POST":
		return s.forkChat(r.Context(), id, m)
	}
	return nil, pass
}

// Imported batches are append-only. A duplicate ID must not replace a message
// from another batch and every parent must be in this thread or this batch.
func (s *Service) addHistoryMessages(r *http.Request, id string, m, newThread M) (any, error) {
	items := list(m["messages"])
	if newThread != nil {
		if len(items) < 1 || len(items) > 20000 {
			return nil, errors.New("请选择 1 到 20000 条临时消息")
		}
	} else if len(items) == 0 || len(items) > 1000 {
		return nil, errors.New("请选择 1 到 1000 条消息")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if newThread != nil {
		if e = putThread(tx, newThread); e != nil {
			return nil, e
		}
	} else if _, e = one(tx, "SELECT id FROM chat_threads WHERE id=?", id); e != nil {
		return nil, e
	}
	parents := map[string]string{}
	for _, raw := range items {
		v := obj(raw)
		k := str(v, "id")
		_, duplicate := parents[k]
		if k == "" || duplicate || v["threadId"] != id || num(v, "createdAt") < 0 ||
			v["role"] != "user" && v["role"] != "system" && v["role"] != "assistant" {
			return nil, errors.New("消息标识、角色或所属对话无效")
		}
		if v["parentId"] != nil && str(v, "parentId") == "" {
			return nil, errors.New("无效的上级消息")
		}
		parents[k] = str(v, "parentId")
	}
	checked := map[string]bool{"": true}
	for k := range parents {
		path := map[string]bool{}
		for node := k; !checked[node]; {
			if path[node] {
				return nil, errors.New("消息分支不能形成循环")
			}
			path[node] = true
			parent, ok := parents[node]
			if !ok {
				if _, e = one(tx, "SELECT id FROM chat_messages WHERE thread_id=? AND id=?", id, node); e != nil {
					return nil, errors.New("找不到本对话的上级消息")
				}
				break
			}
			node = parent
		}
		for node := range path {
			checked[node] = true
		}
	}
	for _, raw := range items {
		v := obj(raw)
		_, e = tx.Exec(
			`INSERT INTO chat_messages(id,thread_id,parent_id,role,content_json,attachments_json,metadata_json,created_at) VALUES(?,?,?,?,?,?,?,?)`,
			v["id"],
			id,
			v["parentId"],
			v["role"],
			encode(v["content"]),
			encode(v["attachments"]),
			encode(v["metadata"]),
			v["createdAt"],
		)
		if e != nil {
			return nil, e
		}
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if newThread != nil {
		return newThread, nil
	}
	out := M{"saved": len(items)}
	if r.URL.Query().Get("echoMessages") != "false" {
		out["messages"] = items
	}
	return out, nil
}
