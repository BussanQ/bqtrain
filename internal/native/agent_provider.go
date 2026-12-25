package native

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"maps"
	"strings"
)

// Reuse provider parameter caps and attachment handling. Insert paired calls
// only at their original positions and never forward desktop routing fields.
func (c connection) toolPayload(payload M) (M, error) {
	responses := c.config["api_type"] == "responses"
	plain := maps.Clone(payload)
	messages := []any{}
	for _, raw := range list(payload["messages"]) {
		msg := obj(raw)
		if msg["role"] == "tool" || msg["content"] == nil && len(list(msg["tool_calls"])) > 0 {
			continue
		}
		messages = append(messages, msg)
	}
	plain["messages"] = messages
	b, e := c.payload(plain)
	if e != nil {
		return nil, e
	}
	if !responses {
		b["messages"], b["tools"] = payload["messages"], payload["tools"]
		return b, nil
	}
	schemas := []M{}
	for _, spec := range payload["tools"].([]M) {
		f := maps.Clone(obj(spec["function"]))
		f["type"] = "function"
		f["strict"] = false
		schemas = append(schemas, f)
	}
	b["tools"] = schemas
	normalized := b["input"].([]M)
	input := []M{}
	for _, raw := range list(payload["messages"]) {
		m := obj(raw)
		if m["role"] == "tool" {
			input = append(input, M{"type": "function_call_output", "call_id": m["tool_call_id"], "output": m["content"]})
			continue
		}
		calls := list(m["tool_calls"])
		if m["content"] != nil || len(calls) == 0 {
			if len(calls) == 0 || m["content"] != "" {
				input = append(input, normalized[0])
			}
			normalized = normalized[1:]
		}
		for _, rawCall := range calls {
			call := obj(rawCall)
			f := obj(call["function"])
			input = append(input, M{"type": "function_call", "call_id": call["id"], "name": f["name"], "arguments": f["arguments"]})
		}
	}
	b["input"] = input
	return b, nil
}

// Only completed Responses items are callable. Partial argument events,
// provider-hosted actions and incomplete responses confer no permission.
func (c connection) responseRound(ctx context.Context, body M, emit emitEvent) (M, *toolRoundResult, error) {
	res, e := c.request(ctx, "/responses", body)
	if e != nil {
		return nil, nil, e
	}
	defer res.Body.Close()
	var final M
	var text strings.Builder
	delta := func(value string) error {
		text.WriteString(value)
		return emit(M{"choices": []M{{"delta": M{"content": value}}}})
	}
	if strings.HasPrefix(res.Header.Get("Content-Type"), "text/event-stream") {
		scan := bufio.NewScanner(io.LimitReader(res.Body, 16<<20))
		scan.Buffer(make([]byte, 4096), 4<<20)
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			var chunk M
			if json.Unmarshal([]byte(line), &chunk) != nil || chunk["error"] != nil || c.key != "" && strings.Contains(encode(chunk), c.key) {
				return nil, nil, badReply
			}
			switch chunk["type"] {
			case "response.output_text.delta", "response.refusal.delta":
				if e = delta(str(chunk, "delta")); e != nil {
					return nil, nil, e
				}
			case "response.completed":
				final = obj(chunk["response"])
			case "response.incomplete", "response.failed", "error":
				return nil, nil, badReply
			}
			if final != nil {
				break
			}
		}
	} else {
		final, e = c.json(res.Body)
		if e != nil {
			return nil, nil, e
		}
	}
	if final == nil || final["status"] != nil && final["status"] != "completed" || final["error"] != nil {
		return nil, nil, badReply
	}
	if t := responseText(final); t != "" && text.Len() == 0 {
		if e = delta(t); e != nil {
			return nil, nil, e
		}
	}
	msg := M{"role": "assistant", "content": text.String()}
	calls := []any{}
	for _, v := range list(final["output"]) {
		item := obj(v)
		if item["type"] != "function_call" {
			continue
		}
		if item["status"] != nil && item["status"] != "completed" || str(item, "call_id") == "" || len(str(item, "arguments")) > 32768 {
			return nil, nil, badReply
		}
		calls = append(calls, M{"type": "function", "id": item["call_id"], "function": M{"name": item["name"], "arguments": item["arguments"]}})
	}
	var result toolRoundResult
	result.observe(M{"usage": responseUsage(final), "timings": final["timings"]}, "")
	if len(calls) > 0 {
		msg["tool_calls"] = calls
	} else {
		if text.Len() == 0 {
			return nil, nil, unsupportedTools
		}
		result.finish = "stop"
	}
	return msg, &result, nil
}
