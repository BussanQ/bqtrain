package native

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
)

// A project attachment is a reference to a user message. Do not duplicate
// data, add it to prompts automatically, or grant access to a working folder.
// Checking both IDs prevents disclosure after a thread is moved.
func (s *Service) sharedAttachments(r *http.Request, m M) (M, error) {
	if !s.owner() {
		return nil, noAccess
	}
	if r.Method == http.MethodGet {
		q := r.URL.Query()
		project := q.Get("project")
		if project == "" {
			return nil, errors.New("请选择一个项目")
		}
		offset, _ := strconv.Atoi(q.Get("offset"))
		if offset < 0 || offset > 1000000 {
			return nil, errors.New("列表位置无效")
		}
		search := strings.TrimSpace(q.Get("q"))
		if len(search) > 512 {
			return nil, errors.New("搜索词过长")
		}
		items, err := rows(s.db, `SELECT m.id message,m.thread_id thread,t.title,m.created_at createdAt,
   a.key slot,json_extract(a.value,'$.id') id,json_extract(a.value,'$.name') name,
   json_extract(a.value,'$.contentType') contentType
   FROM chat_threads t JOIN chat_messages m ON t.id=m.thread_id
   JOIN json_each(m.attachments_json) a
   WHERE t.project_id=? AND m.role='user' AND a.type='object'
   AND json_extract(a.value,'$.sharedProject')=t.project_id
   AND json_type(a.value,'$.id')='text' AND json_type(a.value,'$.name')='text'
   AND instr(lower(json_extract(a.value,'$.name')||' '||t.title),lower(?))>0
   ORDER BY m.created_at DESC,m.rowid DESC,a.key LIMIT 101 OFFSET ?`, project, search, offset)
		if err != nil {
			return nil, err
		}
		return M{"files": items[:min(100, len(items))], "more": len(items) > 100}, nil
	}
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		return nil, pass
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	id, thread, project := str(m, "message"), str(m, "thread"), str(m, "project")
	slot := num(m, "slot")
	if project == "" || id == "" || thread == "" || str(m, "id") == "" || slot < 0 || m["slot"] != float64(slot) {
		return nil, noAccess
	}
	row, err := one(tx, `SELECT m.attachments_json FROM chat_messages m JOIN chat_threads t ON t.id=m.thread_id
 WHERE m.id=? AND m.thread_id=? AND m.role='user' AND t.project_id=?`, id, thread, project)
	if err != nil {
		return nil, errors.New("来源对话已更改，请刷新后重试")
	}
	attachments := list(row["attachments"])
	if slot >= len(attachments) {
		return nil, noAccess
	}
	item := obj(attachments[slot])
	if item["id"] != m["id"] || item["sharedProject"] != project {
		return nil, errors.New("此附件已停止共享")
	}
	delete(item, "sharedProject")
	if !s.owner() {
		return nil, noAccess
	}
	if r.Method == http.MethodPost {
		// The caller is attaching a copy. It must opt in independently before
		// this copy may in turn be reused.
		return M{"attachment": item}, nil
	}
	if _, err = tx.Exec("UPDATE chat_messages SET attachments_json=? WHERE id=? AND thread_id=?", encode(attachments), id, thread); err != nil {
		return nil, err
	}
	return M{"removed": true}, tx.Commit()
}
