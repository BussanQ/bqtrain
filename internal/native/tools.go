package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Studio owns the approval handshake, project/session access, sandbox and MCP
// execution. It calls back into this exact resident through its custom OpenAI
// transport. No provider is registered or persisted and no command runs in Go.
func (s *Service) toolCompletion(ctx context.Context, srv *server, m M) (*http.Response, error) {
	if !s.cfg.Tools || s.ToolClient == nil {
		return nil, errors.New("本地运行环境已禁用工具")
	}
	stream := m["stream"] == true
	auto := m["permission_mode"] == "auto" && m["confirm_tool_calls"] != true
	if !stream && !auto {
		return nil, errors.New("需要审批的工具调用必须使用流式请求")
	}
	if m["bypass_permissions"] == true || m["disable_sandbox"] == true ||
		m["permission_mode"] != nil && m["permission_mode"] != "ask" && m["permission_mode"] != "auto" ||
		m["sandbox_level"] != nil && m["sandbox_level"] != "high" {
		return nil, errors.New("无效的工具权限或沙箱级别")
	}
	allowed := map[string]bool{"web_search": true, "search_knowledge_base": true, "python": true, "terminal": true, "edit_file": true}
	names := []string{}
	for _, v := range list(m["enabled_tools"]) {
		name, _ := v.(string)
		if !allowed[name] {
			return nil, errors.New("未授权的工具")
		}
		names = append(names, name)
	}
	// The desktop always sends the exact set. Studio's legacy API also
	// accepts an omitted set. Keep those calls behind per-call approval.
	if m["enabled_tools"] == nil && m["mcp_enabled"] != true && stream {
		names = []string{"web_search", "python", "terminal", "edit_file"}
		auto = false
	}
	if len(names) == 0 && m["mcp_enabled"] != true {
		return nil, errors.New("请选择要启用的工具")
	}
	if !stream {
		for _, name := range names {
			if name != "web_search" && name != "search_knowledge_base" {
				return nil, errors.New("代码与文件工具需要流式请求以支持审批")
			}
		}
		if m["mcp_enabled"] == true {
			return nil, errors.New("MCP 工具需要流式请求以支持审批")
		}
	}
	if m["mcp_enabled"] == true {
		ids := list(m["mcp_server_ids"])
		if len(ids) == 0 {
			return nil, errors.New("请选择 MCP 服务器")
		}
		for _, id := range ids {
			if v, ok := id.(string); !ok || strings.TrimSpace(v) == "" {
				return nil, errors.New("无效的 MCP 服务器标识")
			}
		}
	}
	// Copy just the desktop protocol fields. Never forward provider overrides,
	// custom headers, arbitrary schemas, or caller-supplied execution flags.
	body := M{
		"provider_type": "custom", "provider_api_type": "chat_completions",
		"provider_base_url": srv.base + "/v1", "provider_request_usage": true,
		"external_model": srv.alias, "model": srv.alias, "stream": true,
		"enable_tools": true, "enabled_tools": names, "studio_tool_history": true,
		"run_tools_locally": true, "sandbox_level": "high",
		"permission_mode": "ask", "confirm_tool_calls": true,
	}
	if auto {
		body["permission_mode"] = "auto"
		body["confirm_tool_calls"] = false
	}
	for _, key := range strings.Fields("thread_id session_id user_message_id messages stream_options temperature top_p top_k min_p repetition_penalty max_tokens presence_penalty seed response_format stop enable_thinking reasoning_effort context_overflow context_policy tool_call_timeout max_tool_calls_per_message mcp_enabled mcp_server_ids rag_scope sandbox_attachments") {
		if val, ok := m[key]; ok {
			body[key] = val
		}
	}
	if srv.ctx > 0 {
		body["context_window"] = srv.ctx
	}
	c, err := s.ToolClient(ctx)
	if err != nil {
		return nil, err
	}
	key, err := c.EncryptCredential(ctx, srv.key)
	if err != nil {
		return nil, err
	}
	body["encrypted_api_key"] = key
	body["cancel_id"] = randomID()
	req, err := http.NewRequestWithContext(ctx, "POST", "/api/inference/chat/completions", strings.NewReader(encode(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Unsloth-Events", "1")
	req.Header.Set("Accept", "text/event-stream")
	// Cancelling the local HTTP stream may leave Studio awaiting approval.
	// Target only this invocation, never another run in the same session.
	cancelStudio := func() {
		if ctx.Err() == nil || s.ctx.Err() != nil {
			return
		}
		stopCtx, cancel := context.WithTimeout(s.ctx, 2*time.Second)
		defer cancel()
		stop, err := http.NewRequestWithContext(stopCtx, "POST", "/api/inference/cancel", strings.NewReader(encode(M{"cancel_id": body["cancel_id"]})))
		if err == nil {
			stop.Header.Set("Content-Type", "application/json")
			if res, err := c.Do(stop); err == nil {
				res.Body.Close()
			}
		}
	}
	res, err := c.Do(req)
	if err != nil {
		cancelStudio()
		return nil, err
	}
	res.Body = &toolStream{res.Body, cancelStudio}
	return res, nil
}

type toolStream struct {
	io.ReadCloser
	cancelStudio func()
}

func (b *toolStream) Close() error {
	err := b.ReadCloser.Close()
	b.cancelStudio()
	return err
}

// Mirror the UI's tool-card protocol in settled history so a reload never
// drops the assistant call and its paired tool response.
func recordTool(parts *[]M, chunk M) bool {
	ev := obj(chunk["_toolEvent"])
	if len(ev) == 0 {
		ev = chunk
	}
	kind := str(ev, "type")
	switch kind {
	case "tool_start", "tool_args", "tool_approved", "tool_output", "tool_end":
	default:
		return false
	}
	id, approval := str(ev, "tool_call_id"), str(ev, "approval_id")
	if id == "" {
		id = approval
	}
	var part M
	for _, p := range *parts {
		if p["type"] == "tool-call" && (id != "" && p["toolCallId"] == id || approval != "" && p["toolApprovalId"] == approval) {
			part = p
			break
		}
	}
	if part == nil {
		if id == "" {
			id = randomID()
		}
		part = M{"type": "tool-call", "toolCallId": id}
		*parts = append(*parts, part)
	}
	if name := str(ev, "tool_name"); name != "" {
		part["toolName"] = name
	}
	if v := ev["arguments"]; v != nil {
		part["args"] = v
	}
	if v := ev["arguments_text"]; v != nil {
		part["argsText"] = v
	}
	if v := obj(ev["provenance"]); len(v) > 0 {
		part["provenance"] = v
		if outcome := str(v, "approval_outcome"); outcome != "" {
			part["approvalOutcome"] = outcome
		}
	}
	switch kind {
	case "tool_start":
		part["pending"] = approval != "" && ev["awaiting_confirmation"] == true
		part["toolApprovalId"] = approval
	case "tool_args":
		part["argsText"] = str(part, "argsText") + str(ev, "delta") + str(ev, "text")
	case "tool_approved":
		part["pending"] = false
	case "tool_output":
		preview := str(part, "output") + str(ev, "output") + str(ev, "text") + str(ev, "delta")
		part["output"] = preview[max(0, len(preview)-16384):]
	case "tool_end":
		part["pending"] = false
		part["isError"] = ev["error"] != nil && ev["error"] != false || part["approvalOutcome"] != nil
		result := ev["result"]
		if result == nil {
			result = ev["error"]
		}
		if result == nil {
			result = str(part, "output")
		}
		part["result"] = result
		// Keep citation cards on reload, just as events.ts does on the wire.
		const divider = "\n__RAG_SOURCES__:"
		if text, ok := result.(string); ok {
			if at := strings.LastIndex(text, divider); at >= 0 {
				var refs []M
				if json.Unmarshal([]byte(text[at+len(divider):]), &refs) == nil && len(refs) > 0 {
					part["result"], part["sources"] = text[:at], refs
				}
			}
		}
	}
	return true
}

// Studio's custom provider requires SSE for the local tool loop. For safe
// non-interactive requests reduce that same loop to an OpenAI chat response.
// If Studio's policy still asks for confirmation the caller cancels the run.
func collectToolReply(body io.Reader, model string) (M, error) {
	var text, reasoning strings.Builder
	var usage M
	finish := "stop"
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 65536), 16<<20)
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "[DONE]" {
			msg := M{"role": "assistant", "content": text.String()}
			if reasoning.Len() > 0 {
				msg["reasoning_content"] = reasoning.String()
			}
			return M{"object": "chat.completion", "id": "chatcmpl-" + randomID(), "created": time.Now().Unix(), "model": model, "usage": usage, "choices": []M{{"index": 0, "message": msg, "finish_reason": finish}}}, nil
		}
		var chunk M
		if err := json.Unmarshal([]byte(line), &chunk); err != nil {
			return nil, err
		}
		ev := obj(chunk["_toolEvent"])
		if len(ev) == 0 {
			ev = chunk
		}
		if ev["awaiting_confirmation"] == true {
			return nil, errors.New("此工具需要审批，请使用流式请求")
		}
		if chunk["error"] != nil && !strings.HasPrefix(str(ev, "type"), "tool_") {
			return nil, errors.New(encode(chunk["error"]))
		}
		if v := obj(chunk["usage"]); len(v) > 0 {
			usage = v
		}
		if rows := list(chunk["choices"]); len(rows) > 0 {
			choice := obj(rows[0])
			delta := obj(choice["delta"])
			text.WriteString(str(delta, "content"))
			reasoning.WriteString(str(delta, "reasoning_content"))
			reasoning.WriteString(str(delta, "reasoning"))
			if value := str(choice, "finish_reason"); value != "" {
				finish = value
			}
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("工具调用连接提前结束")
}
