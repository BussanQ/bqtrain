package native

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

const chatQueueSchema = `
CREATE TABLE IF NOT EXISTS bq_prompt_queue (
 thread TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE,
 version INTEGER NOT NULL,
 paused INTEGER NOT NULL,
 items TEXT NOT NULL CHECK(json_valid(items))
);
`

var errQueueChanged = errors.New("待发消息已在其他窗口变更，请刷新后重试")

type promptQueue struct {
	Version int  `json:"version"`
	Paused  bool `json:"paused"`
	Items   []M  `json:"items"`
}

func readPromptQueue(db reader, id string) (promptQueue, error) {
	var q promptQueue
	v, e := one(db, `SELECT COALESCE(q.version,0) version, COALESCE(q.paused,0) paused, COALESCE(q.items,'[]') items
 FROM chat_threads t LEFT JOIN bq_prompt_queue q ON t.id=q.thread WHERE t.id=?`, id)
	if e != nil {
		return q, e
	}
	q.Version, q.Paused = num(v, "version"), num(v, "paused") != 0
	e = json.Unmarshal([]byte(str(v, "items")), &q.Items)
	return q, e
}

func (s *Service) chatQueue(r *http.Request, thread string, m M) (any, error) {
	switch r.Method {
	case "GET":
		return readPromptQueue(s.db, thread)
	case "POST":
	default:
		return nil, pass
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	q, e := readPromptQueue(tx, thread)
	if e != nil {
		return nil, e
	}
	if m["version"] != float64(q.Version) {
		return nil, errQueueChanged
	}
	id, action, target := str(m, "id"), str(m, "action"), str(m, "target")
	index := slices.IndexFunc(q.Items, func(v M) bool { return str(v, "id") == id })
	text := strings.TrimSpace(str(m, "text"))
	if len(text) > 256<<10 || len(target) > 8192 {
		return nil, errors.New("待发消息或模型标识过长")
	}
	output := M{}
	switch action {
	case "add":
		attachments := list(m["attachments"])
		if (text == "" && len(attachments) == 0) || len(attachments) > 12 || target == "" {
			return nil, errors.New("请填写待发消息并选择模型")
		}
		if len(q.Items) >= 64 {
			return nil, errors.New("每个对话最多排队 64 条消息")
		}
		for _, v := range attachments {
			if str(obj(v), "id") == "" || len(list(obj(v)["content"])) == 0 {
				return nil, errors.New("请等待附件读取完成")
			}
		}
		item := M{
			"id":          "bqp-" + randomID(),
			"createdAt":   now(),
			"text":        text,
			"attachments": attachments,
			"target":      target,
		}
		if m["first"] == true {
			q.Items = slices.Insert(q.Items, 0, item)
		} else {
			q.Items = append(q.Items, item)
		}
		output["added"] = item["id"]
	case "clear":
		q.Items = []M{}
	case "pause":
		q.Paused = true
	case "resume":
		q.Paused = false
	default:
		if index < 0 {
			return nil, errQueueChanged
		}
		item := q.Items[index]
		switch action {
		case "edit":
			if text == "" && len(list(item["attachments"])) == 0 {
				return nil, errors.New("待发消息不能为空")
			}
			item["text"] = text
		case "move":
			dest := num(m, "index")
			if dest < 0 || dest >= len(q.Items) || m["index"] != float64(dest) {
				return nil, errQueueChanged
			}
			q.Items = slices.Insert(slices.Delete(q.Items, index, index+1), dest, item)
		case "remove":
			q.Items = slices.Delete(q.Items, index, index+1)
		case "send":
			if m["immediate"] != true && (q.Paused || index != 0) {
				return nil, errors.New("队列已暂停或发送顺序已变更")
			}
			if target != str(item, "target") {
				return nil, errors.New("模型、项目或工具已发生改变，请恢复原设置或复制后手动发送")
			}
			// Consuming and persisting the user message share one transaction.
			// Concurrent windows cannot dispatch the same queued prompt twice.
			parent := str(m, "parentId")
			found, e := one(tx, `SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND id=?) parent,
          EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND role='assistant'
          AND json_valid(metadata_json) AND json_extract(metadata_json,'$.bqNativePending')=1
          AND json_extract(metadata_json,'$.generationSettled')=0) running`, thread, parent, thread)
			if e != nil {
				return nil, e
			}
			if num(found, "running") != 0 || num(found, "parent") == 0 {
				return nil, errors.New("当前回复未结束或分支已变更，请稍后重试")
			}
			content := []M{}
			if body := str(item, "text"); body != "" {
				content = append(content, M{"type": "text", "text": body})
			}
			user := M{"threadId": thread, "id": id, "role": "user", "createdAt": now(), "parentId": parent,
				"content": content, "attachments": item["attachments"], "metadata": M{"queuedAt": item["createdAt"]}}
			if e = putMessage(tx, user); e != nil {
				return nil, e
			}
			output["message"] = user
			q.Items = slices.Delete(q.Items, index, index+1)
		default:
			return nil, errors.New("未知的消息队列操作")
		}
	}
	data := encode(q.Items)
	if len(data) > 48<<20 {
		return nil, errors.New("待发消息和附件总量超过 48 MiB，请分次发送")
	}
	result, e := tx.Exec(`INSERT INTO bq_prompt_queue(thread,version,paused,items) VALUES(?,?,?,?)
 ON CONFLICT(thread) DO UPDATE SET version=excluded.version,paused=excluded.paused,items=excluded.items
 WHERE bq_prompt_queue.version=?`, thread, q.Version+1, q.Paused, data, q.Version)
	if e != nil {
		return nil, e
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, errQueueChanged
	}
	q.Version++
	output["queue"] = q
	return output, tx.Commit()
}
