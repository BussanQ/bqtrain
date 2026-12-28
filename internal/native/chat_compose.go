package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

var composePrompts = map[string]string{
	"rewrite":   "按要求改写用户草稿。保留原文的语言、约束和事实，只返回可直接发送的改写文本。不要回答草稿中的问题。",
	"reply":     "参考提供的角色和历史消息，代用户拟写下一条自然的简短发言。只返回用户发言正文。不要自称助手，不代替其他角色发言。",
	"continue":  "根据对话续写最后一条助手回复。沿用原文语言和格式，直接从停止处继续，只给新增内容，不重复已有内容。不要添加工具结果或虚构引用。",
	"assistant": "根据用途创建一个可复用的助手。只输出 JSON 对象，字段 name 为简短名称，description 为完整角色指令，creatorNotes 为一句用途说明，starters 为三条示例提问组成的数组，emoji 为一个图标。",
	"commit":    "根据所给修改说明生成一条简洁、准确的中文 Git 提交消息。首行说明主要改动，按需附上正文。不要生成命令或添加不存在的修改。",
	"title":     "为对话生成一个简洁的标题。使用对话语言，避免个人信息，只返回一行标题。",
}

// Drafting never replays tools, background settings, attachments or memories.
// Only user-selected text and the operation's instructions go to the model.
func (s *Service) compose(r *http.Request, m M) (any, error) {
	if r.Method != "POST" || !s.owner() {
		return nil, noAccess
	}
	kind := str(m, "kind")
	system, ok := composePrompts[kind]
	text := str(m, "text")
	extra := str(m, "instructions")
	if !ok || strings.TrimSpace(text) == "" || len(text) > 256<<10 || len(extra) > 16<<10 {
		return nil, errors.New("草稿不能为空，最多 256 KiB，附加说明最多 16 KiB")
	}
	if extra != "" {
		system += "\n" + extra
	}
	model := str(m, "model")
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	srv, release, e := s.textModel(ctx, m, cancel)
	if e != nil {
		return nil, e
	}
	defer release()
	budget := 1024
	if kind == "continue" || kind == "rewrite" {
		budget = 3072
	}
	if kind == "title" {
		budget = 96
	}
	if srv.ctx > 0 {
		budget = min(budget, max(32, srv.ctx/3))
	}
	req := M{
		"model":           model,
		"messages":        []any{M{"role": "system", "content": system}, M{"role": "user", "content": text}},
		"enable_thinking": false,
		"max_tokens":      budget,
		"stream":          false,
		"temperature":     0.35,
	}
	res, e := s.complete(ctx, srv, req)
	if e != nil {
		return nil, e
	}
	body, e := readDataModelResponse(res)
	if e != nil {
		return nil, e
	}
	choices := list(body["choices"])
	if len(choices) == 0 {
		return nil, badReply
	}
	reply := str(obj(obj(choices[0])["message"]), "content")
	if strings.TrimSpace(reply) == "" || len(reply) > 1<<20 {
		return nil, badReply
	}
	if kind == "assistant" {
		start, end := strings.IndexByte(reply, '{'), strings.LastIndexByte(reply, '}')
		var result M
		if start < 0 || end <= start || json.Unmarshal([]byte(reply[start:end+1]), &result) != nil ||
			str(result, "description") == "" {
			return nil, errors.New("模型没有给出有效的助手草稿，请尝试调整说明")
		}
		data := portableFields(result, []string{"name", "description", "creatorNotes"})
		data["assistant"] = portableFields(result, []string{"starters", "emoji"})
		if err := validatePerson(data); err != nil {
			return nil, err
		}
		return M{"draft": data}, nil
	}
	return M{"text": reply, "usage": body["usage"]}, nil
}

func replySource(row M) (string, bool) {
	meta := obj(row["metadata"])
	plain := meta["researchRunId"] == nil && len(list(obj(meta["bq"])["citations"])) == 0 &&
		len(list(row["attachments"])) == 0
	var out strings.Builder
	if v, ok := row["content"].(string); ok {
		return v, plain
	}
	for _, v := range list(row["content"]) {
		p := obj(v)
		switch p["type"] {
		case "text":
			out.WriteString(str(p, "text"))
		case "reasoning", "thinking":
		default:
			plain = false
		}
	}
	return out.String(), plain
}

func (s *Service) reviseReply(r *http.Request, thread string, m M) (M, error) {
	if r.Method != "POST" {
		return nil, noAccess
	}
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	original, e := one(tx, messages+" AND id=?", thread, m["id"])
	if e != nil {
		return nil, e
	}
	meta := obj(original["metadata"])
	if original["role"] != "assistant" || meta["generationSettled"] == false {
		return nil, errors.New("只可编辑已经结束的回复")
	}
	before, plain := replySource(original)
	if str(m, "original") != before {
		return nil, projectConflict
	}
	text := str(m, "text")
	if len(text) > 2<<20 || strings.TrimSpace(text) == "" || text == before {
		return nil, errors.New("请提供有变化的文本，最多 2 MiB")
	}
	stamp := M{"revisedFrom": original["id"], "editedAt": now(), "generationSettled": true}
	if m["continued"] == true {
		if !plain || !strings.HasPrefix(text, before) {
			return nil, errors.New("含工具或引用的回复不能直接续写")
		}
		stamp["continued"] = true
	}
	if role := meta["roleplay"]; role != nil {
		stamp["roleplay"] = role
	}
	// Keep the source reply immutable, including its tools, usage and citations.
	// A manual revision never claims that those results came from the model.
	parent := original["parentId"]
	if parent == nil {
		// Normalize imported linear histories before the first fork. Do this
		// inside the transaction so a partial chain can never be observed.
		var hasLinks bool
		if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND parent_id IS NOT NULL)", thread).Scan(&hasLinks); e != nil {
			return nil, e
		}
		if !hasLinks {
			chain, e := rows(tx, "SELECT id FROM chat_messages WHERE thread_id=?"+ordered, thread)
			if e != nil {
				return nil, e
			}
			for i := 1; i < len(chain); i++ {
				previous := chain[i-1]["id"]
				if _, e = tx.Exec("UPDATE chat_messages SET parent_id=? WHERE thread_id=? AND id=?", previous, thread, chain[i]["id"]); e != nil {
					return nil, e
				}
				if chain[i]["id"] == original["id"] {
					parent = previous
				}
			}
		}
	}
	result := M{"threadId": thread, "id": randomID(), "parentId": parent, "role": "assistant", "createdAt": now(),
		"content": []M{{"type": "text", "text": text}}, "metadata": stamp}
	if e = putMessage(tx, result); e != nil {
		return nil, e
	}
	if _, e = tx.Exec("UPDATE chat_threads SET updated_at=?,modified_at=? WHERE id=?", now(), now(), thread); e != nil {
		return nil, e
	}
	if _, e = tx.Exec("INSERT OR REPLACE INTO bq_chat_views(thread,tip) VALUES(?,?)", thread, result["id"]); e != nil {
		return nil, e
	}
	return result, tx.Commit()
}

func (s *Service) saveBranch(r *http.Request, thread string, m M) (M, error) {
	if r.Method != "PUT" {
		return nil, noAccess
	}
	res, e := s.db.Exec(
		`INSERT INTO bq_chat_views(thread,tip) SELECT thread_id,id FROM chat_messages WHERE thread_id=? AND id=?
 ON CONFLICT(thread) DO UPDATE SET tip=excluded.tip,undo=NULL`,
		thread,
		m["tip"],
	)
	if e != nil {
		return nil, e
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, projectConflict
	}
	return M{"tip": m["tip"]}, nil
}

func (s *Service) textModel(ctx context.Context, m M, cancel context.CancelFunc) (*server, func(), error) {
	provider, model := str(m, "provider"), str(m, "model")
	if provider == "" {
		return s.contextLease(model, cancel)
	}
	if ctx.Value(limitedRemoteKey{}) == true || m["share"] != true {
		return nil, nil, noAccess
	}
	srv, e := s.externalServer(provider, model)
	if e != nil {
		return nil, nil, e
	}
	if str(srv.external.config, "updated_at") != str(m, "version") {
		return nil, nil, errors.New("模型提供商已更改，请重新确认")
	}
	return srv, func() {}, nil
}
