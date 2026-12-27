package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

type run struct {
	expiry                                 *time.Timer
	mu                                     sync.Mutex
	id, thread, assistant, status, problem string
	started, ended                         int64
	events                                 []string
	changed                                chan struct{}
}

func (j *run) snapshot() M {
	return M{
		"id":                 j.id,
		"status":             j.status,
		"threadId":           j.thread,
		"assistantMessageId": j.assistant,
		"error":              j.problem,
		"createdAt":          j.started,
		"startedAt":          j.started,
		"completedAt":        j.ended,
		"lastEventSeq":       len(j.events),
	}
}

func (j *run) emit(kind string, payload M, at int64) {
	msg := M{"createdAt": at, "seq": len(j.events) + 1, "type": kind, "payload": payload}
	if j.ended != 0 {
		snapshot := j.snapshot()
		snapshot["lastEventSeq"] = len(j.events) + 1
		msg["run"] = snapshot
	}
	j.events = append(j.events, encode(msg))
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *run) follow(w http.ResponseWriter, r *http.Request) (any, error) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	if after < 0 {
		return nil, errors.New("事件位置无效")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ctl := http.NewResponseController(w)
	for {
		j.mu.Lock()
		events, ch, ended := j.events, j.changed, j.ended != 0
		j.mu.Unlock()
		for after < len(events) {
			if _, e := fmt.Fprintf(w, "data: %s\n\n", events[after]); e != nil {
				return nil, sent
			}
			after++
		}
		if ctl.Flush() != nil || ended {
			return nil, sent
		}
		select {
		case <-ch:
		case <-r.Context().Done():
			return nil, sent
		}
	}
}

func (s *Service) chat(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	const base = "inference/chat-runs"
	if p == "inference/active-generations" {
		s.mu.Lock()
		ids := []string{}
		for id := range s.active {
			ids = append(ids, id)
		}
		s.mu.Unlock()
		return M{"count": len(ids), "active": ids}, nil
	}
	if strings.HasPrefix(p, base+"/") {
		path := strings.Split(strings.TrimPrefix(p, base+"/"), "/")
		id := path[0]
		s.mu.Lock()
		j, g := s.runs[id], s.active[id]
		s.mu.Unlock()
		if j == nil {
			return nil, pass
		}
		if len(path) > 1 {
			switch path[1] {
			case "cancel":
				if g != nil && r.Method == "POST" {
					g.cancel()
				}
			case "events":
				return j.follow(w, r)
			default:
				return nil, errors.New("无效生成路径")
			}
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		return j.snapshot(), nil
	}
	if r.Method != "POST" {
		return nil, errors.New("需要 POST 请求")
	}
	if p == "inference/cancel" {
		s.mu.Lock()
		g := s.active[str(m, "cancel_id")]
		s.mu.Unlock()
		if g != nil {
			g.cancel()
		}
		return M{"cancelled": g != nil}, nil
	}
	req := m
	id := str(req, "cancel_id")
	if p == base {
		req = obj(m["requestPayload"])
		id = str(m, "runId")
		if id == "" || str(m, "threadId") == "" || str(m, "assistantMessageId") == "" {
			return nil, errors.New("生成缺少标识")
		}
	}
	if id == "" {
		id = randomID()
	}
	_, projectContext := req["native_project_context"]
	if projectContext && (p != base && p != "inference/chat/completions" || !s.owner() || !validProjectContextRequest(req)) {
		return nil, noAccess
	}
	if p == "/v1/chat/completions" && (req["enable_tools"] == true || req["native_tools"] == true || req["mcp_enabled"] == true) {
		return nil, noAccess
	}
	if req["enable_tools"] == true && req["native_tools"] == nil && p != "inference/chat/count_tokens" {
		req["native_tools"] = true
	}
	nativeTools := req["native_tools"] == true && req["enable_tools"] == true
	if nativeTools && (len(list(req["tools"])) > 0 || req["provider_base_url"] != nil || req["encrypted_api_key"] != nil) {
		return nil, noAccess
	}
	if nativeTools && (!s.owner() || !s.cfg.Tools) {
		return nil, noAccess
	}
	if p == base {
		external := str(req, "provider_id") != "" || str(req, "external_model") != ""
		if text := strings.TrimSpace(s.chatInstructions(str(m, "threadId"), external) + "\n" + s.skillInstructions(req)); text != "" {
			messages := list(req["messages"])
			if len(messages) > 0 && obj(messages[0])["role"] == "system" && str(obj(messages[0]), "content") != "" {
				system := obj(messages[0])
				system["content"] = text + "\n" + str(system, "content")
			} else {
				req["messages"] = append([]any{M{"role": "system", "content": text}}, messages...)
			}
		}
	}
	model := str(req, "model")
	var srv *server
	if str(req, "provider_id") != "" || str(req, "external_model") != "" {
		if !nativeTools && (req["enable_tools"] == true || req["mcp_enabled"] == true) || len(list(req["tools"])) > 0 || p == "inference/chat/count_tokens" {
			return nil, pass
		}
		model = str(req, "external_model")
		var err error
		srv, err = s.externalServer(str(req, "provider_id"), model)
		if nativeTools && err == pass {
			return nil, unsupportedTools
		}
		if err != nil {
			return nil, err
		}
		if v := req["provider_version"]; v != nil && v != srv.external.config["updated_at"] {
			return nil, errors.New("提供商配置已改变，请重新选择并确认分享范围")
		}
		delete(req, "provider_version")
		if v := req["provider_type"]; v != nil && v != srv.external.config["provider_type"] {
			return nil, errors.New("提供商配置已更改，请重新选择模型")
		}
	}
	s.mu.Lock()
	if srv == nil {
		srv = s.resident(model)
		if req["native_engine"] == "splash" && (srv == nil || srv.engine != "splash") {
			s.mu.Unlock()
			return nil, errors.New("所选 Splash 模型已卸载或引擎已变更，请重新加载")
		}
	}
	if srv == nil {
		s.mu.Unlock()
		return nil, errors.New("请求的本地模型未加载，请先加载模型")
	}
	if s.active[id] != nil || s.runs[id] != nil {
		s.mu.Unlock()
		return nil, errors.New("生成标识重复")
	}
	if srv.stopping {
		s.mu.Unlock()
		return nil, errors.New("正在切换模型")
	}
	parent := r.Context()
	if p == base {
		parent = s.ctx
	}
	ctx, cancel := context.WithCancel(parent)
	s.active[id] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	release := func() { cancel(); s.releaseGeneration(id) }
	if projectContext {
		thread, user := str(req, "thread_id"), str(req, "user_message_id")
		if p == base {
			thread, user = str(m, "threadId"), str(m, "userMessageId")
		}
		if err := s.applyProjectContext(req, srv, thread, user); err != nil {
			release()
			return nil, err
		}
	}
	if p == base {
		req["cancel_id"] = id
		req["thread_id"] = m["threadId"]
		req["user_message_id"] = m["userMessageId"]
		j := &run{id: id, thread: str(m, "threadId"), assistant: str(m, "assistantMessageId"), status: "running", started: now(), changed: make(chan struct{})}
		metadata := M{"generationRunId": id, "generationSettled": false, "bqNativePending": true, "generationStatus": "running", "serverManaged": true}
		if role := m["assistantRoleplay"]; role != nil {
			metadata["roleplay"] = role
		}
		msg := M{
			"threadId":  j.thread,
			"id":        j.assistant,
			"role":      "assistant",
			"createdAt": j.started,
			"parentId":  m["userMessageId"],
			"content":   []M{},
			"metadata":  metadata,
		}
		result, e := s.db.Exec("INSERT INTO chat_messages(id,thread_id,role,parent_id,created_at,content_json,metadata_json) SELECT ?,?,'assistant',?,?,'[]',? WHERE EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND id=?)", j.assistant, j.thread, m["userMessageId"], j.started, encode(metadata), j.thread, m["userMessageId"])
		if e != nil {
			release()
			return nil, e
		}
		if n, _ := result.RowsAffected(); n != 1 {
			release()
			return nil, errors.New("未找到本次请求对应的用户消息")
		}
		s.mu.Lock()
		s.runs[id] = j
		s.mu.Unlock()
		initial := j.snapshot()
		s.wg.Add(1)
		go func() { defer s.wg.Done(); s.generate(ctx, srv, req, j, msg, release) }()
		return initial, nil
	}
	defer release()
	if p == "inference/chat/count_tokens" {
		n, e := srv.count(ctx, req)
		return M{"input_tokens": n}, e
	}
	if p == "inference/chat/completions" && req["stream"] == true && srv.external == nil {
		req["timings_per_token"] = true
	}
	res, e := s.complete(ctx, srv, req)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	if req["enable_tools"] == true && req["stream"] != true && res.StatusCode == http.StatusOK {
		reply, err := collectToolReply(res.Body, model)
		if err != nil {
			cancel()
		}
		return reply, err
	}
	w.Header().Set("Content-Type", res.Header.Get("Content-Type"))
	w.WriteHeader(res.StatusCode)
	ctl := http.NewResponseController(w)
	buf := make([]byte, 32768)
	for {
		n, err := res.Body.Read(buf)
		if n > 0 {
			if _, e = w.Write(buf[:n]); e != nil {
				break
			}
			ctl.Flush()
		}
		if err != nil {
			break
		}
	}
	return nil, sent
}

func (srv *server) count(ctx context.Context, m M) (int, error) {
	get := func(path string, body M) (M, error) {
		res, e := srv.do(ctx, path, body)
		if e != nil {
			return nil, e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			return nil, fmt.Errorf("分词失败 HTTP %d", res.StatusCode)
		}
		var data M
		e = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&data)
		return data, e
	}
	if srv.engine == "splash" {
		v, e := get("/v1/chat/completions/count_tokens", m)
		return num(v, "input_tokens"), e
	}
	a, e := get("/apply-template", M{"messages": m["messages"], "chat_template_kwargs": m["chat_template_kwargs"]})
	if e != nil {
		return 0, e
	}
	v, e := get("/tokenize", M{"content": a["prompt"], "parse_special": true})
	if e != nil {
		return 0, e
	}
	return len(list(v["tokens"])), nil
}

type timedResponse struct {
	io.ReadCloser
	timer  *time.Timer
	cancel context.CancelFunc
}

func (b *timedResponse) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if n > 0 || err != nil {
		b.timer.Stop()
	}
	return n, err
}

func (b *timedResponse) Close() error {
	b.timer.Stop()
	b.cancel()
	return b.ReadCloser.Close()
}

func (s *Service) complete(ctx context.Context, srv *server, m M) (*http.Response, error) {
	delete(m, "native_citations")
	if m["native_tools"] == true && m["enable_tools"] == true {
		return s.agentResponse(ctx, srv, m), nil
	}
	delete(m, "native_tools")
	delete(m, "share_tool_results")
	if srv.external != nil {
		m["model"] = srv.id
		return srv.external.complete(ctx, m)
	}
	if m["enable_tools"] == true {
		return nil, unsupportedTools
	}
	m["model"] = srv.alias
	if srv.engine != "splash" {
		if v := m["repetition_penalty"]; v != nil {
			m["repeat_penalty"] = v
		}
		if v, ok := m["enable_thinking"].(bool); ok {
			kwargs := obj(m["chat_template_kwargs"])
			kwargs["enable_thinking"] = v
			m["chat_template_kwargs"] = kwargs
		}
		delete(m, "repetition_penalty")
		delete(m, "enable_thinking")
	}
	if m["stream"] == true && m["stream_options"] == nil {
		m["stream_options"] = M{"include_usage": true}
	}
	for _, k := range []string{
		"thread_id",
		"session_id",
		"user_message_id",
		"cancel_id",
		"enable_tools",
		"enabled_tools",
		"mcp_enabled",
	} {
		delete(m, k)
	}
	if m["context_overflow"] == "truncate_oldest" && srv.ctx > 0 {
		a := list(m["messages"])
		start := 0
		if len(a) > 0 && obj(a[0])["role"] == "system" {
			start = 1
		}
		for len(a) > start+1 {
			n, e := srv.count(ctx, m)
			if e != nil || n+1 < srv.ctx {
				break
			}
			a = append(a[:start], a[start+1:]...)
			m["messages"] = a
		}
	}
	minutes := num(M{"minutes": s.get("first_token_timeout_minutes", 20)}, "minutes")
	if minutes <= 0 || minutes > 10080 {
		return srv.do(ctx, "/v1/chat/completions", m)
	}
	reqCtx, cancel := context.WithCancel(ctx)
	timer := time.AfterFunc(time.Duration(minutes)*time.Minute, cancel)
	res, e := srv.do(reqCtx, "/v1/chat/completions", m)
	if e != nil {
		timer.Stop()
		cancel()
		if ctx.Err() == nil && errors.Is(e, context.Canceled) {
			return nil, errors.New("等待首个令牌超时")
		}
		return nil, e
	}
	res.Body = &timedResponse{ReadCloser: res.Body, timer: timer, cancel: cancel}
	return res, nil
}

func (s *Service) generate(ctx context.Context, srv *server, req M, j *run, msg M, release func()) {
	finishMonitor := s.trackRequest(j.id, "/api/inference/chat-runs", srv.id, false)
	req["stream"] = true
	if srv.external == nil {
		req["timings_per_token"] = true
	}
	var stats chatStats
	parts := []M{}
	usage := M{"model": srv.id}
	if refs := list(req["native_citations"]); len(refs) > 0 && len(encode(refs)) <= 20000 {
		usage["citations"] = refs
	}
	lastSave := time.Now()
	var finish string
	consume := func() error {
		res, e := s.complete(ctx, srv, req)
		if e != nil {
			return e
		}
		defer res.Body.Close()
		if res.StatusCode != 200 {
			raw, _ := io.ReadAll(io.LimitReader(res.Body, 2000))
			return fmt.Errorf("%s HTTP %d %s", srv.engine, res.StatusCode, raw)
		}
		scan := bufio.NewScanner(res.Body)
		scan.Buffer(make([]byte, 65536), 16<<20)
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			line = strings.TrimSpace(line)
			if line == "[DONE]" {
				return nil
			}
			var chunk M
			if e = json.Unmarshal([]byte(line), &chunk); e != nil {
				return e
			}
			at := now()
			if !recordTool(&parts, chunk) && chunk["error"] != nil {
				return errors.New(encode(chunk["error"]))
			}
			if items := list(chunk["choices"]); len(items) > 0 {
				choice := obj(items[0])
				delta := obj(choice["delta"])
				if v := str(choice, "finish_reason"); v != "" {
					finish = v
				}
				for _, k := range []string{"reasoning_content", "reasoning", "content"} {
					t := str(delta, k)
					if t == "" {
						continue
					}
					if usage["firstMs"] == nil && strings.TrimSpace(t) != "" && at >= j.started {
						usage["firstMs"] = at - j.started
					}
					kind := "reasoning"
					if k == "content" {
						kind = "text"
					}
					n := len(parts)
					if n > 0 && parts[n-1]["type"] == kind {
						parts[n-1]["text"] = str(parts[n-1], "text") + t
					} else {
						parts = append(parts, M{"type": kind, "text": t})
					}
				}
			}
			stats.observe(chunk, srv.engine)
			j.mu.Lock()
			j.emit("chunk", chunk, at)
			j.mu.Unlock()
			if time.Since(lastSave) > time.Second {
				// A process restart can only recover this checkpoint. Keep timing
				// and text together without claiming the whole turn has finished.
				checkpoint := maps.Clone(usage)
				stats.save(checkpoint)
				checkpoint["partial"] = true
				if _, e := s.db.Exec("UPDATE chat_messages SET content_json=?,metadata_json=json_set(metadata_json,'$.bq',json(?)) WHERE id=? AND thread_id=? AND json_extract(metadata_json,'$.generationRunId')=?", encode(parts), encode(checkpoint), j.assistant, j.thread, j.id); e != nil {
					return e
				}
				lastSave = time.Now()
			}
		}
		if scan.Err() != nil {
			return scan.Err()
		}
		return errors.New("推理连接提前结束")
	}
	e := consume()
	for _, part := range parts {
		if part["pending"] == true {
			part["pending"] = false
			part["isError"] = true
			part["result"] = "调用已停止"
		}
	}
	j.mu.Lock()
	j.status = "completed"
	j.ended = now()
	reason := ""
	if ctx.Err() != nil {
		j.status = "cancelled"
		reason = "cancelled"
	} else if e != nil {
		j.status = "failed"
		j.problem = e.Error()
		usage["error"] = j.problem
		reason = "interrupted"
	} else if finish == "length" {
		reason = "length"
	}
	stats.save(usage)
	if j.ended > j.started {
		usage["elapsed"] = j.ended - j.started
	}
	meta := obj(msg["metadata"])
	delete(meta, "bqNativePending")
	meta["bq"] = usage
	meta["generationSettled"] = true
	meta["generationStatus"] = j.status
	meta["generationSeq"] = len(j.events) + 1
	if reason != "" {
		meta["incomplete"] = M{"reason": reason}
	}
	for _, part := range parts {
		if part["type"] == "tool-call" {
			part["pending"] = false
		}
	}
	msg["content"] = parts
	// A deleted assistant or thread must not be recreated by a late response.
	if _, e = s.db.Exec("UPDATE chat_messages SET content_json=?,metadata_json=? WHERE id=? AND thread_id=? AND json_extract(metadata_json,'$.generationRunId')=?", encode(parts), encode(meta), j.assistant, j.thread, j.id); e != nil {
		j.status = "failed"
		j.problem = e.Error()
	}
	release()
	finishMonitor(j.status, M{"prompt_tokens": usage["promptTokens"], "completion_tokens": usage["tokens"]})
	j.emit("status", M{"status": j.status, "error": j.problem}, j.ended)
	j.mu.Unlock()
	// Keep completed runs for reconnects. Settled history is already on disk.
	j.expiry = time.AfterFunc(15*time.Minute, func() { s.mu.Lock(); delete(s.runs, j.id); s.mu.Unlock() })
}
