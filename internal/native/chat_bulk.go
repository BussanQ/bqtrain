package native

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

func (s *Service) bulkChats(ctx context.Context, m M) (M, error) {
	action := str(m, "action")
	ids := list(m["ids"])
	if !s.owner() || len(ids) > 20000 || len(ids) == 0 && action != "read_all" {
		return nil, noAccess
	}
	requested := map[string]bool{}
	for _, value := range ids {
		id, ok := value.(string)
		if !ok || id == "" || len(id) > 4096 {
			return nil, noAccess
		}
		requested[id] = true
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if action == "read_all" {
		result, e := tx.Exec(`INSERT OR REPLACE INTO bq_thread_reads(thread,seen)
 SELECT id,MAX(?,coalesce(updated_at,created_at)) FROM chat_threads`, now())
		if e != nil {
			return nil, e
		}
		count, e := result.RowsAffected()
		if e != nil {
			return nil, e
		}
		return M{"count": count}, tx.Commit()
	}
	// A comparison appears as one row in history. Apply every operation to
	// both lanes in the same transaction, even if only one ID was supplied.
	data, e := rows(
		tx,
		`WITH selection AS (SELECT id,pair_id FROM chat_threads WHERE id IN (SELECT value FROM json_each(?)))
 SELECT id,coalesce(nullif(pair_id,''),id) AS item FROM chat_threads
 WHERE id IN (SELECT id FROM selection) OR pair_id IN (SELECT pair_id FROM selection WHERE pair_id!='') ORDER BY updated_at DESC`,
		encode(ids),
	)
	if e != nil {
		return nil, e
	}
	keys := []string{}
	seen := map[string]bool{}
	targets := []string{}
	for _, row := range data {
		id, key := str(row, "id"), str(row, "item")
		delete(requested, id)
		if !seen[key] {
			keys = append(keys, key)
			seen[key] = true
		}
		targets = append(targets, id)
	}
	if len(requested) > 0 {
		return nil, errors.New("部分对话已经更改，请刷新后重试")
	}
	out := M{"count": len(keys), "ids": targets}
	moved := []string{}
	var cleanup *scratchCleanup
	defer func() {
		if cleanup != nil && cleanup.finish(false) > 0 {
			s.log("部分会话文件夹未能自动恢复")
		}
	}()
	switch action {
	case "move":
		target, ok := m["projectId"]
		if !ok {
			return nil, noAccess
		}
		project, _ := target.(string)
		if target != nil && project == "" {
			return nil, errors.New("请选择项目或移出项目")
		}
		if project != "" {
			var active bool
			if e = tx.QueryRow("SELECT archived=0 FROM chat_projects WHERE id=?", project).Scan(&active); e != nil ||
				!active {
				return nil, errors.New("目标项目已归档或不存在")
			}
		}
		changed, err := rows(
			tx,
			"SELECT id FROM chat_threads WHERE id IN (SELECT value FROM json_each(?)) AND COALESCE(project_id,'')!=?",
			encode(targets),
			project,
		)
		if err != nil {
			return nil, err
		}
		for _, item := range changed {
			moved = append(moved, str(item, "id"))
		}
		if len(moved) > 0 {
			var busy bool
			e = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id IN (SELECT value FROM json_each(?)) AND json_extract(metadata_json,'$.generationSettled')=0)`, encode(moved)).
				Scan(&busy)
			if e != nil {
				return nil, e
			}
			if busy {
				return nil, errors.New("请等待回复结束后再移动对话")
			}
			_, e = tx.Exec(`UPDATE chat_threads SET project_id=?,modified_at=?,
          settings_json=json_remove(CASE WHEN json_type(settings_json)='object' THEN settings_json ELSE '{}' END,
             '$.fileProject','$.projectFileAccess','$.projectAttachments','$.permissionMode','$.mcpChatServerIds','$.mcpEnabledForChat')
          WHERE id IN (SELECT value FROM json_each(?))`, target, now(), encode(moved))
			if e != nil {
				return nil, e
			}
		}
		if _, ok := m["title"]; ok {
			title := strings.TrimSpace(str(m, "title"))
			if len(keys) != 1 || title == "" || utf8.RuneCountInString(title) > 200 {
				return nil, errors.New("请选择一条对话，并输入 1 至 200 字的新标题")
			}
			_, e = tx.Exec(
				"UPDATE chat_threads SET title=?,modified_at=? WHERE id IN (SELECT value FROM json_each(?))",
				title,
				now(),
				encode(targets),
			)
		}
		out["moved"] = moved
	case "read", "unread":
		_, e = tx.Exec(`INSERT OR REPLACE INTO bq_thread_reads(thread,seen) SELECT id,
    CASE WHEN ? THEN 0 ELSE max(?,coalesce(updated_at,created_at)) END FROM chat_threads WHERE id IN (SELECT value FROM json_each(?))`, action == "unread", now(), encode(targets))
	case "archive", "restore":
		_, e = tx.Exec(
			"UPDATE chat_threads SET archived=?,sleep_until=NULL,modified_at=? WHERE id IN (SELECT value FROM json_each(?))",
			action == "archive",
			now(),
			encode(targets),
		)
	case "rename":
		title := strings.TrimSpace(str(m, "title"))
		if len(keys) != 1 || title == "" || utf8.RuneCountInString(title) > 200 {
			return nil, errors.New("请选择一条对话，并输入 1 至 200 字的新标题")
		}
		_, e = tx.Exec(
			"UPDATE chat_threads SET title=?,modified_at=? WHERE id IN (SELECT value FROM json_each(?))",
			title,
			now(),
			encode(targets),
		)
	case "pin", "unpin", "delete":
		prefs, err := rows(tx, "SELECT value_json FROM chat_settings WHERE key='pinnedChatIds'")
		if err != nil {
			return nil, err
		}
		pinned := []string{}
		if action == "pin" {
			pinned = slices.Clone(keys)
		}
		if len(prefs) != 0 {
			for _, v := range list(prefs[0]["value"]) {
				if k, ok := v.(string); ok && !seen[k] {
					pinned = append(pinned, k)
				}
			}
		}
		_, e = tx.Exec(
			"INSERT OR REPLACE INTO chat_settings(key,value_json,updated_at) VALUES('pinnedChatIds',?,datetime('now'))",
			encode(pinned),
		)
		out["pinned"] = pinned
		if e == nil && action == "delete" {
			if m["confirmed"] != true {
				return nil, errors.New("请确认删除所选对话")
			}
			if m["delete_sandbox"] == true {
				if m["confirm_sandbox"] != true {
					return nil, errors.New("请确认同时删除对话的沙盒目录")
				}
				cleanup, e = s.stageChatFiles(ctx, tx, targets)
				if e != nil {
					return nil, e
				}
			}
			_, e = tx.Exec("DELETE FROM chat_threads WHERE id IN (SELECT value FROM json_each(?))", encode(targets))
		}
	default:
		return nil, noAccess
	}
	if e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	if cleanup != nil {
		out["sandboxes"] = len(cleanup.files)
		out["cleanup_failed"] = cleanup.finish(true)
		cleanup = nil
	}
	if len(moved) > 0 {
		for _, id := range moved {
			s.revoke("threads/" + id)
		}
		s.releaseThreadContexts(moved)
	}
	if action == "delete" {
		s.releaseThreadContexts(targets)
		_, _ = s.cleanSlots(true)
		for _, id := range targets {
			s.revoke("threads/" + id)
		}
	}
	return out, nil
}
