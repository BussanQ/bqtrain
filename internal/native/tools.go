package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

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

// Closing a streaming response must also cancel any pending tool approval.
type toolStream struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *toolStream) Close() error {
	b.cancel()
	return b.ReadCloser.Close()
}
