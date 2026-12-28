package native

import (
	"context"
	"errors"
	"strings"
)

// The copied prefix remains independent if either end of a fork is removed.
// Do not reconnect a child to an unrelated import which reuses a deleted ID.
const forkSchema = `
CREATE INDEX IF NOT EXISTS bq_fork_parent ON chat_threads(forked_from_thread_id,forked_from_message_id);
CREATE TRIGGER IF NOT EXISTS bq_delete_fork_parent AFTER DELETE ON chat_threads BEGIN
 UPDATE chat_threads SET forked_from_thread_id=NULL,forked_from_message_id=NULL
 WHERE forked_from_thread_id=OLD.id;
END;
`

// Imported histories may have no parent links. Use their linear order only
// when the entire history is flat. Never copy a sibling of the selected turn.
func forkPrefix(entries []M, tip string) ([]M, error) {
	flat := true
	byID := make(map[string]M, len(entries))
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
	if byID[tip] == nil || tip == "" {
		return nil, errors.New("分支起点不存在")
	}
	chain := []M{}
	for k := tip; k != ""; {
		msg, exists := byID[k]
		if !exists {
			return nil, errors.New("消息链不完整")
		}
		if msg == nil {
			return nil, errors.New("消息链异常")
		}
		if obj(msg["metadata"])["generationSettled"] == false {
			return nil, errors.New("请等待回复结束后再创建分支")
		}
		byID[k] = nil
		chain = append(chain, msg)
		k = str(msg, "parentId")
	}
	return chain, nil
}

func (s *Service) forkChat(ctx context.Context, id string, m M) (M, error) {
	child, tip := str(m, "newThreadId"), str(m, "messageId")
	if strings.TrimSpace(child) == "" || child == "." || child == ".." || strings.ContainsAny(child, "/\\\x00") ||
		len(child) > 255 {
		return nil, errors.New("缺少对话 ID")
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	thread, e := one(tx, threads+" WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	entries, e := rows(tx, messages+ordered, id)
	if e != nil {
		return nil, e
	}
	chain, e := forkPrefix(entries, tip)
	if e != nil {
		return nil, e
	}
	stamp := now()
	thread["id"], thread["forkedFromThreadId"], thread["forkedFromMessageId"] = child, id, tip
	thread["pairId"], thread["sleepUntil"], thread["archived"] = nil, nil, false
	// A single lane copied from a comparison must appear as its own thread.
	if thread["modelType"] == "model1" || thread["modelType"] == "model2" {
		thread["modelType"] = "base"
	}
	suffix := " · 分支"
	if m["locale"] == "en" {
		suffix = " · Fork"
	}
	thread["title"] = str(thread, "title") + suffix
	thread["createdAt"], thread["updatedAt"] = stamp, stamp
	if e = putThread(tx, thread); e != nil {
		return nil, e
	}
	if _, e = tx.Exec("INSERT INTO bq_scenes(thread,scene) SELECT ?,json_set(scene,'$.threadId',?) FROM bq_scenes WHERE thread=?", child, child, id); e != nil {
		return nil, e
	}

	var parent any
	for i := len(chain) - 1; i >= 0; i-- {
		msg := chain[i]
		msg["parentId"], msg["id"], msg["threadId"] = parent, randomID(), child
		parent = msg["id"]
		delete(obj(msg["metadata"]), "bookmark")
		if e = putMessage(tx, msg); e != nil {
			return nil, e
		}
	}
	if _, e = tx.Exec("UPDATE chat_threads SET forked_from_message_id=?,fork_boundary_message_id=? WHERE id=?", tip, parent, child); e != nil {
		return nil, e
	}
	// Persist the copied tip even when historical timestamps are out of order.
	if _, e = tx.Exec("INSERT INTO bq_chat_views(thread,tip) VALUES(?,?)", child, parent); e != nil {
		return nil, e
	}
	thread["forkBoundaryMessageId"] = parent
	return M{"thread": thread}, tx.Commit()
}
