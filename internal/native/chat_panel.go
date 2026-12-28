package native

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

const panelSchema = `
CREATE TABLE IF NOT EXISTS bq_chat_plans(
 thread TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE,items_json TEXT NOT NULL,revision TEXT NOT NULL,updated INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS bq_side_chats(
 id TEXT PRIMARY KEY,thread TEXT NOT NULL REFERENCES chat_threads(id) ON DELETE CASCADE,title TEXT NOT NULL,
 tip TEXT NOT NULL,revision TEXT NOT NULL,turns_json TEXT NOT NULL,updated INTEGER NOT NULL,removed INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS bq_side_thread ON bq_side_chats(thread,updated DESC);`

var stalePanel = errors.New("对话内容已改变，请刷新后重试")

func chatPlanSpec(thread string) toolSpec {
	item := M{"type": "object", "properties": M{
		"text":   M{"type": "string", "minLength": float64(1), "maxLength": float64(512)},
		"status": M{"type": "string", "enum": []any{"pending", "in_progress", "completed"}}},
		"required": []any{"text", "status"}, "additionalProperties": false}
	return toolSpec{name: "update_plan", display: "更新对话待办", source: "plan", thread: thread,
		description: "Replace the task checklist for this chat. Send the complete checklist including completed items. Keep at most one step in_progress. This does not run any task.",
		schema: M{
			"type": "object",
			"properties": M{
				"items": M{"type": "array", "items": item, "minItems": float64(1), "maxItems": float64(64)},
			},
			"required":             []any{"items"},
			"additionalProperties": false,
		}}
}
func readChatPlan(db reader, thread string) (M, error) {
	return one(
		db,
		`SELECT coalesce(p.items_json,'[]') items_json,coalesce(p.revision,'') revision,coalesce(p.updated,0) updated
 FROM chat_threads t LEFT JOIN bq_chat_plans p ON p.thread=t.id WHERE t.id=?`,
		thread,
	)
}
func (s *Service) writeChatPlan(ctx context.Context, thread, revision string, raw any) (M, error) {
	items := list(raw)
	if items == nil || len(items) > 64 {
		return nil, errors.New("最多 64 条待办")
	}
	running := false
	clean := []M{}
	for _, v := range items {
		item := obj(v)
		text, status := strings.TrimSpace(str(item, "text")), str(item, "status")
		if text == "" || utf8.RuneCountInString(text) > 512 || strings.ContainsAny(text, "\x00\r\n") ||
			!slices.Contains([]string{"pending", "in_progress", "completed"}, status) {
			return nil, errors.New("请检查待办的内容和状态")
		}
		if status == "in_progress" {
			if running {
				return nil, errors.New("只能有一个进行中的步骤")
			}
			running = true
		}
		clean = append(clean, M{"text": text, "status": status})
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	current, e := readChatPlan(tx, thread)
	if e != nil || current["revision"] != revision {
		return nil, stalePanel
	}
	if !s.owner() {
		return nil, noAccess
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO bq_chat_plans(thread,items_json,revision,updated) VALUES(?,?,?,?)", thread, encode(clean), randomID(), now()); e != nil {
		return nil, e
	}
	out, e := readChatPlan(tx, thread)
	if e != nil {
		return nil, e
	}
	return out, tx.Commit()
}

func (s *Service) chatPlanHTTP(r *http.Request, id string, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	switch r.Method {
	case "GET":
		return readChatPlan(s.db, id)
	case "PUT":
		v, ok := m["revision"].(string)
		if !ok {
			return nil, stalePanel
		}
		return s.writeChatPlan(r.Context(), id, v, m["items"])
	}
	return nil, pass
}

func (s *Service) cleanupSideChats(ctx context.Context) {
	_, _ = s.db.ExecContext(ctx, "DELETE FROM bq_side_chats WHERE removed>0 AND removed<=?", now())
}

func (s *Service) sideHTTP(r *http.Request, thread string, path []string, m M) (any, error) {
	if !s.owner() || len(path) > 1 || !scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	id := str(m, "id")
	if len(path) == 0 {
		switch r.Method {
		case "GET":
			if id := r.URL.Query().Get("id"); id != "" {
				return one(s.db, sideRecord+" WHERE thread=? AND id=? AND removed=0", thread, id)
			}
			s.cleanupSideChats(r.Context())
			result, e := rows(
				s.db,
				`SELECT id,title,revision,updated,json_array_length(turns_json) AS count FROM bq_side_chats
    WHERE thread=? AND removed=0 ORDER BY updated DESC`,
				thread,
			)
			return M{"chats": result}, e
		case "POST":
			return s.sideReply(r, thread, m)
		case "DELETE":
			return s.hideSide(r.Context(), thread, id, str(m, "revision"), false)
		}
	} else if r.Method == "POST" {
		switch path[0] {
		case "restore":
			return s.hideSide(r.Context(), thread, id, str(m, "revision"), true)
		case "review":
			input, e := s.sideInput(thread, m)
			if e != nil {
				return nil, e
			}
			return M{"review": input.stamp, "messages": input.messages, "tip": input.tip}, nil
		}
	}
	return nil, pass
}

const sideRecord = "SELECT id,title,revision,tip,turns_json,updated FROM bq_side_chats"

func (s *Service) hideSide(ctx context.Context, thread, id, revision string, undo bool) (M, error) {
	var result sql.Result
	var e error
	next := randomID()
	until := now() + 15000
	if undo {
		result, e = s.db.ExecContext(
			ctx,
			`UPDATE bq_side_chats SET removed=0,revision=? WHERE thread=? AND id=? AND revision=? AND removed>?`,
			next,
			thread,
			id,
			revision,
			now(),
		)
	} else {
		result, e = s.db.ExecContext(ctx, `UPDATE bq_side_chats SET removed=?,revision=? WHERE thread=? AND id=? AND revision=? AND removed=0`, until, next, thread, id, revision)
	}
	if e != nil {
		return nil, e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, stalePanel
	}
	return M{"id": id, "revision": next, "until": until}, nil
}
