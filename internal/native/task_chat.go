package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

func (s *Service) scheduledAnswer(ctx context.Context, t, r M) (M, error) {
	if usesAgent(t) {
		if !s.cfg.Tools {
			return nil, noAccess
		}
		if e := s.validTaskGrant(t); e != nil {
			return nil, e
		}
		t["activeRunID"] = r["id"]
	}
	if strings.HasPrefix(str(t, "model"), "external::") {
		id, model := externalTarget(str(t, "model"))
		srv, e := s.externalServer(id, model)
		if e != nil {
			return nil, e
		}
		return s.taskCompletion(ctx, t, srv)
	}
	if s.member != nil {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		srv, release, e := s.member.borrow(str(t, "model"), cancel)
		if e != nil {
			return nil, e
		}
		defer release()
		return s.taskCompletion(ctx, t, srv)
	}
	id, quant := taskModel(t)
	s.mu.Lock()
	srv := s.resident(id)
	s.mu.Unlock()
	if (srv == nil || quant != "" && srv.q != quant) && id != "" && r["load"] == true {
		// A timer must not implicitly fetch weights or replace an active chat.
		opts, _ := s.override(id, quant)
		plan := s.modelChoice(id, quant, opts)
		opts["engine"] = plan.Engine
		var checkpoint *weight
		switch plan.Engine {
		case "splash":
		case "mlx-lm", "transformers":
			v, ok := s.checkpoint(id, quant)
			if !ok || v.partial || !v.supportsTextEngine(plan.Engine) {
				return nil, errors.New("独立 mlx-lm 需要完整的 MLX 或 Safetensors 文本模型，请检查加载偏好")
			}
			opts["n_parallel"] = 1
			checkpoint = &v
		case "llama.cpp":
			if v, ok := s.find(id, quant); !ok || v.partial {
				return nil, errors.New("请先在模型库下载完整 GGUF 或修改 llama.cpp 加载偏好")
			}
		default:
			return nil, errors.New("请先在模型库加载模型，或选择支持本机推理的引擎")
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", "/api/inference/load", nil)
		opts["require_idle"], opts["alongside"], opts["task_local_only"] = true, true, true
		if e := validateNumbers(opts); e != nil {
			return nil, e
		}
		if _, e := s.loadNative(req, id, quant, opts, checkpoint); e != nil {
			return nil, e
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	key := "scheduled-" + str(r, "id")
	s.mu.Lock()
	srv = s.resident(id)
	if srv == nil || quant != "" && quant != srv.q || s.active[key] != nil {
		s.mu.Unlock()
		return nil, errors.New("没有可用的本机模型，请先加载 GGUF、MLX 或为任务指定模型并允许加载")
	}
	s.active[key] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	defer s.releaseGeneration(key)
	return s.taskCompletion(ctx, t, srv)
}

func (s *Service) taskCompletion(ctx context.Context, t M, srv *server) (M, error) {
	req, parent, e := s.taskPrompt(t, srv)
	if e != nil {
		return nil, e
	}
	var message, body M
	var cards []M
	if usesAgent(t) && needsTaskTools(t) {
		for k, v := range taskToolRequest(t) {
			req[k] = v
		}
		var usage M
		message, usage, e = s.agentLoop(ctx, srv, req, t, func(chunk M) error { recordTool(&cards, chunk); return nil })
		if e != nil {
			return nil, e
		}
		body = M{"usage": usage}
	} else {
		res, e := s.complete(ctx, srv, req)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("本地推理失败 %s", res.Status)
		}

		if e = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&body); e != nil {
			return nil, e
		}
		choices := list(body["choices"])
		if len(choices) == 0 {
			return nil, errors.New("模型没有返回回答")
		}
		message = obj(obj(choices[0])["message"])

	}
	if str(message, "content") == "" {
		return nil, errors.New("模型未返回文本")
	}
	model, kind := srv.id, "local"
	if srv.external != nil {
		model = str(t, "model")
		kind = str(srv.external.config, "provider_type")
	}
	return M{
		"cards":        cards,
		"model":        model,
		"providerType": kind,
		"quant":        srv.q,
		"parent":       parent,
		"text":         message["content"],
		"reasoning":    message["reasoning_content"],
		"usage":        body["usage"],
	}, nil
}

var taskVariable = regexp.MustCompile(`{{\s*([a-zA-Z_$][a-zA-Z0-9_$.-]*)\s*}}`)

func taskSystemPrompt(settings M, at time.Time) string {
	var vars M
	_ = json.Unmarshal([]byte(str(settings, "systemVariables")), &vars)
	return taskVariable.ReplaceAllStringFunc(str(settings, "systemPrompt"), func(match string) string {
		key := taskVariable.FindStringSubmatch(match)[1]
		switch key {
		case "$date":
			return at.Format(dayLayout)
		case "$time":
			return at.Format("15:04:05")
		case "$now":
			return at.Format("2006-01-02T15:04:05-07:00")
		}
		var current any = vars
		for _, part := range strings.Split(key, ".") {
			next, ok := obj(current)[part]
			if !ok {
				return match
			}
			current = next
		}
		if current == nil {
			return ""
		}
		if text, ok := current.(string); ok {
			return text
		}
		return encode(current)
	})
}

// Follow the selected parent chain, including old linear chats without
// recorded parents. Do not send sibling branches or open attachments on disk.
func taskHistory(msgs []M) ([]any, any) {
	if len(msgs) == 0 {
		return nil, nil
	}
	byID := map[string]M{}
	previous := ""
	linked := false
	for _, m := range msgs {
		if m["parentId"] != nil {
			linked = true
		} else if !linked {
			m["parentId"] = previous
		}
		previous = str(m, "id")
		byID[previous] = m
	}
	var turns []any
	total := 0
	for m := byID[previous]; m != nil && len(turns) < 40; m = byID[str(m, "parentId")] {
		delete(byID, str(m, "id"))
		role := str(m, "role")
		if role != "assistant" && role != "user" {
			continue
		}
		var parts []string
		extract := func(content any) {
			if text, ok := content.(string); ok {
				parts = append(parts, text)
			}
			for _, v := range list(content) {
				if part := obj(v); part["type"] == "text" {
					parts = append(parts, str(part, "text"))
				}
			}
		}
		extract(m["content"])
		for _, attachment := range list(m["attachments"]) {
			extract(obj(attachment)["content"])
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if text == "" {
			continue
		}
		total += utf8.RuneCountInString(text)
		if total > 48000 && len(turns) > 0 {
			break
		}
		if n := len(turns); n > 0 && obj(turns[n-1])["role"] == role {
			prev := obj(turns[n-1])
			prev["content"] = text + "\n\n" + str(prev, "content")
		} else {
			turns = append(turns, M{"role": role, "content": text})
		}
	}
	slices.Reverse(turns)
	if len(turns) > 0 && obj(turns[0])["role"] == "assistant" {
		turns = turns[1:]
	}
	if len(turns) > 0 && obj(turns[len(turns)-1])["role"] == "user" {
		turns = append(turns, M{"role": "assistant", "content": "[No recorded reply.]"})
	}
	return turns, previous
}

func (s *Service) taskPrompt(t M, srv *server) (M, any, error) {
	req := M{"model": srv.id, "stream": false, "context_overflow": "truncate_oldest"}
	var parent any
	var history []any
	zone, e := time.LoadLocation(str(t, "timezone"))
	if e != nil {
		return nil, nil, e
	}
	local := time.Now().In(zone)
	global := obj(obj(s.get("client_preferences", nil))["globalSystemPrompt"])
	system := []string{taskSystemPrompt(global, local)}
	if t["skills"] != nil {
		var instructions string
		stamp, e := s.taskFingerprint(s.db, t, &instructions)
		if e != nil || stamp != str(t, "toolGrant") || !s.cfg.Tools {
			return nil, nil, grantNeeded
		}
		system = append(system, instructions)
	}
	if t["threadId"] != nil {
		thread, e := one(s.db, threads+" WHERE id=? AND pair_id IS NULL", t["threadId"])
		if e != nil {
			return nil, nil, e
		}
		if t["projectId"] == nil {
			t["projectId"] = thread["projectId"]
		}
		msgs, e := rows(
			s.db,
			messages+" ORDER BY created_at, CASE role WHEN 'system' THEN 0 WHEN 'user' THEN 1 ELSE 2 END,id",
			t["threadId"],
		)
		if e != nil {
			return nil, nil, e
		}
		history, parent = taskHistory(msgs)
		saved, e := savedChatSettings(s.db)
		if e != nil {
			return nil, nil, e
		}
		key, quant := srv.id, srv.q
		if srv.external != nil {
			key, quant = str(t, "model"), ""
		}
		params := chatDefaultsForModel(saved, key, quant)
		for k, v := range obj(thread["settings"]) {
			params[k] = v
		}
		if p := taskSystemPrompt(params, local); p != "" {
			system = append(system, p)
		}
		for k, dst := range map[string]string{"maxTokens": "max_tokens", "temperature": "temperature", "topP": "top_p", "topK": "top_k", "minP": "min_p", "presencePenalty": "presence_penalty", "repetitionPenalty": "repetition_penalty"} {
			if v := params[k]; v != nil && (k != "maxTokens" || num(params, k) > 0) {
				req[dst] = v
			}
		}
	}
	if t["projectId"] != nil {
		var instructions sql.NullString
		if e := s.db.QueryRow("SELECT CASE WHEN archived=0 THEN instructions END FROM chat_projects WHERE id=?", t["projectId"]).Scan(&instructions); e != nil {
			return nil, nil, e
		}
		if instructions.String != "" {
			system = append([]string{instructions.String}, system...)
		}
	}
	system = append(
		system,
		"Scheduled task at "+local.Format(
			"2006-01-02 15:04",
		)+" ("+str(
			t,
			"timezone",
		)+"). Complete the request directly without follow-up questions.",
	)
	system = slices.DeleteFunc(system, func(s string) bool { return strings.TrimSpace(s) == "" })
	if len(system) > 0 {
		history = append([]any{M{"role": "system", "content": strings.Join(system, "\n\n")}}, history...)
	}
	req["messages"] = append(history, M{"role": "user", "content": t["prompt"]})
	if effort := str(t, "reasoningEffort"); effort != "" {
		req["enable_thinking"] = effort != "off"
		if effort == "lowest" {
			effort = "low"
		} else if effort == "highest" {
			effort = "high"
		}
		if effort != "off" {
			req["reasoning_effort"] = effort
		}
	}
	return req, parent, nil
}

func saveScheduledChat(tx *sql.Tx, t, r, a M) (string, error) {
	tid := str(t, "threadId")
	start := int64(num(r, "startedAt"))
	end := max(now(), start+1)
	if tid == "" {
		tid = randomID()
		if e := putThread(tx, M{"id": tid, "title": t["title"], "modelType": "base", "modelId": a["model"], "modelGgufVariant": a["quant"], "projectId": t["projectId"], "archived": t["archiveSuccessful"], "createdAt": start, "updatedAt": end}); e != nil {
			return "", e
		}
		if _, e := tx.Exec("UPDATE chat_threads SET scheduled_task_id=? WHERE id=?", t["id"], tid); e != nil {
			return "", e
		}
	} else if _, e := tx.Exec("UPDATE chat_threads SET updated_at=?,modified_at=? WHERE id=?", end, end, tid); e != nil {
		return "", e
	}
	source := M{"taskId": t["id"], "runId": r["id"]}
	uid := randomID()
	if e := putMessage(tx, M{"id": uid, "parentId": a["parent"], "threadId": tid, "role": "user", "content": []M{{"type": "text", "text": t["prompt"]}}, "metadata": M{"scheduledTask": source}, "createdAt": start}); e != nil {
		return "", e
	}
	parts, _ := a["cards"].([]M)
	if str(a, "reasoning") != "" {
		parts = append(parts, M{"type": "reasoning", "text": a["reasoning"]})
	}
	parts = append(parts, M{"type": "text", "text": a["text"]})
	meta := M{
		"scheduledTask": source,
		"usage":         a["usage"],
		"responseDetails": M{
			"modelId":         a["model"],
			"modelLabel":      a["model"],
			"responseModelId": a["model"],
			"providerType":    a["providerType"],
			"startedAt":       start,
			"finishedAt":      end,
			"durationMs":      end - start,
		},
	}
	return tid, putMessage(
		tx,
		M{
			"id":        randomID(),
			"parentId":  uid,
			"threadId":  tid,
			"role":      "assistant",
			"content":   parts,
			"metadata":  meta,
			"createdAt": end,
		},
	)
}
