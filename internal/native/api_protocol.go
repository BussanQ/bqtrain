package native

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// API compatibility translates wire formats only. A tool described by an
// API client is returned to that client, never bound to a workspace tool.
const (
	responsePath = "/v1/responses"
	messagePath  = "/v1/messages"
	countPath    = "/v1/messages/count_tokens"
)

type clientProtocol struct {
	path   string
	custom map[string]bool
}

var errClientProtocol = errors.New("Unsupported content block, tool, or request parameter")

func apiCredential(r *http.Request) ([32]byte, bool) {
	bearer, key := r.Header.Values("Authorization"), r.Header.Values("X-Api-Key")
	if len(key) > 0 {
		if len(bearer) != 0 || len(key) != 1 || key[0] == "" ||
			r.URL.Path != messagePath && r.URL.Path != countPath && r.URL.Path != "/v1/models" {
			return [32]byte{}, false
		}
		return sha256.Sum256([]byte("Bearer " + key[0])), true
	}
	if len(bearer) != 1 || !strings.HasPrefix(bearer[0], "Bearer ") {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(bearer[0])), true
}

func protocolBlocks(v any, images bool) (any, error) {
	if text, ok := v.(string); ok {
		return text, nil
	}
	if list(v) == nil {
		return nil, errClientProtocol
	}
	var lines []string
	parts := []any{}
	for _, raw := range list(v) {
		block := obj(raw)
		switch str(block, "type") {
		case "text", "input_text", "output_text":
			text, ok := block["text"].(string)
			if !ok {
				return nil, errClientProtocol
			}
			parts = append(parts, M{"type": "text", "text": text})
			lines = append(lines, text)
		case "image", "input_image", "image_url":
			if !images {
				return nil, errClientProtocol
			}
			data := str(block, "image_url")
			if data == "" {
				data = str(obj(block["image_url"]), "url")
			}
			if source := obj(block["source"]); source["type"] == "base64" {
				data = "data:" + str(source, "media_type") + ";base64," + str(source, "data")
			}
			if !strings.HasPrefix(data, "data:image/") {
				return nil, errClientProtocol
			}
			parts = append(parts, M{"type": "image_url", "image_url": M{"url": data}})
		case "thinking", "redacted_thinking", "reasoning":
			// Provider-specific opaque/signed reasoning cannot be replayed.
		default:
			return nil, errClientProtocol
		}
	}
	if len(parts) == len(lines) {
		return strings.Join(lines, "\n"), nil
	}
	return parts, nil
}

func (p *clientProtocol) toolDefinitions(raw any) ([]any, error) {
	if raw == nil {
		return nil, nil
	}
	if list(raw) == nil || len(list(raw)) > 256 {
		return nil, errClientProtocol
	}
	tools := []any{}
	seen := map[string]bool{}
	for _, v := range list(raw) {
		def := obj(v)
		name := str(def, "name")
		schema := def["parameters"]
		switch str(def, "type") {
		case "", "custom":
			if p.path == responsePath {
				if def["type"] != "custom" {
					return nil, errClientProtocol
				}
				p.custom[name] = true
				schema = toolParameters(M{"input": M{"type": "string"}}, "input")
			} else {
				schema = def["input_schema"]
			}
		case "function":
			if p.path != responsePath {
				return nil, errClientProtocol
			}
		default:
			return nil, errClientProtocol
		}
		if name == "" || !mcpName.MatchString(name) || seen[name] {
			return nil, errClientProtocol
		}
		seen[name] = true
		if schema == nil {
			schema = M{"type": "object", "properties": M{}}
		}
		if obj(schema)["type"] != "object" {
			return nil, errClientProtocol
		}
		tools = append(
			tools,
			M{
				"type":     "function",
				"function": M{"name": name, "description": str(def, "description"), "parameters": schema},
			},
		)
	}
	return tools, nil
}
func protocolToolCall(id, name, arguments string) (M, error) {
	if id == "" || len(id) > 256 || !mcpName.MatchString(name) {
		return nil, errClientProtocol
	}
	var check M
	if json.Unmarshal([]byte(arguments), &check) != nil || check == nil {
		return nil, errClientProtocol
	}
	return M{"id": id, "type": "function", "function": M{"name": name, "arguments": arguments}}, nil
}

func (p *clientProtocol) responsesInput(req M) ([]any, error) {
	out := []any{}
	if instructions := str(req, "instructions"); instructions != "" {
		out = append(out, M{"role": "system", "content": instructions})
	}
	if text, ok := req["input"].(string); ok {
		return append(out, M{"role": "user", "content": text}), nil
	}
	if len(list(req["input"])) == 0 {
		return nil, errClientProtocol
	}
	for _, v := range list(req["input"]) {
		item := obj(v)
		switch item["type"] {
		case nil, "message":
			role := str(item, "role")
			if role == "developer" {
				role = "system"
			}
			if role != "assistant" && role != "system" && role != "user" {
				return nil, errClientProtocol
			}
			content, e := protocolBlocks(item["content"], role == "user")
			if e != nil {
				return nil, e
			}
			out = append(out, M{"role": role, "content": content})
		case "reasoning":
			continue
		case "function_call", "custom_tool_call":
			args := str(item, "arguments")
			if item["type"] == "custom_tool_call" {
				args = encode(M{"input": str(item, "input")})
			}
			call, e := protocolToolCall(str(item, "call_id"), str(item, "name"), args)
			if e != nil {
				return nil, e
			}
			if len(out) > 0 && obj(out[len(out)-1])["role"] == "assistant" {
				previous := obj(out[len(out)-1])
				previous["tool_calls"] = append(list(previous["tool_calls"]), call)
			} else {
				out = append(out, M{"role": "assistant", "content": nil, "tool_calls": []any{call}})
			}
		case "function_call_output", "custom_tool_call_output":
			messages, e := protocolToolResult(str(item, "call_id"), item["output"], false)
			if e != nil {
				return nil, e
			}
			out = append(out, messages...)
		default:
			return nil, errClientProtocol
		}
	}
	return out, nil
}

func protocolToolResult(id string, content any, failed bool) ([]any, error) {
	if id == "" || len(id) > 256 {
		return nil, errClientProtocol
	}
	if content == nil {
		content = ""
	}
	v, e := protocolBlocks(content, true)
	if e != nil {
		return nil, e
	}
	result, _ := v.(string)
	var images []any
	if blocks := list(v); blocks != nil {
		texts := []string{}
		for _, part := range blocks {
			if obj(part)["type"] == "image_url" {
				images = append(images, part)
			} else {
				texts = append(texts, str(obj(part), "text"))
			}
		}
		result = strings.Join(texts, "\n")
	}
	if failed {
		result = "Tool error: " + result
	}
	out := []any{M{"role": "tool", "tool_call_id": id, "content": result}}
	if len(images) > 0 {
		out = append(out, M{"role": "user", "content": images})
	}
	return out, nil
}

func (p *clientProtocol) anthropicInput(req M) ([]any, error) {
	out := []any{}
	if req["system"] != nil {
		sys, e := protocolBlocks(req["system"], false)
		if e != nil {
			return nil, e
		}
		out = append(out, M{"role": "system", "content": sys})
	}
	if len(list(req["messages"])) == 0 {
		return nil, errClientProtocol
	}
	for _, v := range list(req["messages"]) {
		msg := obj(v)
		role := str(msg, "role")
		if role != "assistant" && role != "user" {
			return nil, errClientProtocol
		}
		if text, ok := msg["content"].(string); ok {
			out = append(out, M{"role": role, "content": text})
			continue
		}
		if len(list(msg["content"])) == 0 {
			return nil, errClientProtocol
		}
		blocks, calls := []any{}, []any{}
		for _, block := range list(msg["content"]) {
			part := obj(block)
			switch part["type"] {
			case "tool_use":
				if role != "assistant" {
					return nil, errClientProtocol
				}
				call, e := protocolToolCall(str(part, "id"), str(part, "name"), encode(part["input"]))
				if e != nil {
					return nil, e
				}
				calls = append(calls, call)
			case "tool_result":
				if role != "user" {
					return nil, errClientProtocol
				}
				result, e := protocolToolResult(str(part, "tool_use_id"), part["content"], part["is_error"] == true)
				if e != nil {
					return nil, e
				}
				out = append(out, result...)
			default:
				blocks = append(blocks, part)
			}
		}
		if len(blocks) > 0 || len(calls) > 0 {
			text, e := protocolBlocks(blocks, role == "user")
			if e != nil {
				return nil, e
			}
			row := M{"role": role, "content": text}
			if len(calls) > 0 {
				row["tool_calls"] = calls
			}
			out = append(out, row)
		}
	}
	return out, nil
}

func (p *clientProtocol) normalize(req M) (M, error) {
	if p.path != messagePath && p.path != countPath && p.path != responsePath {
		return req, nil
	}
	if req["previous_response_id"] != nil || req["conversation"] != nil || req["background"] == true ||
		req["store"] == true ||
		req["mcp_servers"] != nil {
		return nil, errors.New("This endpoint is stateless. Send full history and client-side tools with store=false")
	}
	for _, key := range []string{"native_tools", "enable_tools", "mcp_enabled", "mcp_server_ids", "bypass_permissions", "disable_sandbox", "rag_scope"} {
		if _, exists := req[key]; exists {
			return nil, errClientProtocol
		}
	}
	p.custom = map[string]bool{}
	tools, e := p.toolDefinitions(req["tools"])
	if e != nil {
		return nil, e
	}
	out := M{"model": req["model"]}
	for _, k := range []string{"stream", "temperature", "top_p", "parallel_tool_calls", "enable_thinking", "reasoning_effort"} {
		if v := req[k]; v != nil {
			out[k] = v
		}
	}
	if out["reasoning_effort"] == nil {
		if effort := str(obj(req["reasoning"]), "effort"); effort != "" {
			out["reasoning_effort"] = effort
		}
	}
	if out["enable_thinking"] == nil {
		switch obj(req["thinking"])["type"] {
		case "enabled", "adaptive":
			out["enable_thinking"] = true
		case "disabled":
			out["enable_thinking"] = false
		}
	}
	if len(tools) > 0 {
		out["tools"] = tools
	}
	if choice := req["tool_choice"]; choice != nil && len(tools) > 0 {
		kind, ok := choice.(string)
		if !ok {
			kind = str(obj(choice), "type")
		}
		switch kind {
		case "auto", "none", "required":
			out["tool_choice"] = kind
		case "any":
			out["tool_choice"] = "required"
		case "function", "tool", "custom":
			name := str(obj(choice), "name")
			if !mcpName.MatchString(name) {
				return nil, errClientProtocol
			}
			out["tool_choice"] = M{"type": "function", "function": M{"name": name}}
		default:
			return nil, errClientProtocol
		}
		if obj(choice)["disable_parallel_tool_use"] == true {
			out["parallel_tool_calls"] = false
		}
	}
	var messages []any
	if p.path == responsePath {
		messages, e = p.responsesInput(req)
		if v := req["max_output_tokens"]; v != nil {
			out["max_tokens"] = v
		}
		format := obj(obj(req["text"])["format"])
		if format["type"] == "json_object" {
			out["response_format"] = M{"type": "json_object"}
		}
		if format["type"] == "json_schema" {
			out["response_format"] = M{
				"type": "json_schema",
				"json_schema": M{
					"name":   str(format, "name"),
					"schema": format["schema"],
					"strict": format["strict"] == true,
				},
			}
		}
	} else {
		messages, e = p.anthropicInput(req)
		if v := req["max_tokens"]; v != nil {
			out["max_tokens"] = v
		}
		if v := req["stop_sequences"]; len(list(v)) > 0 {
			out["stop"] = v
		}
		if format := obj(obj(req["output_config"])["format"]); format["type"] == "json_schema" {
			out["response_format"] = M{"type": "json_schema", "json_schema": M{"name": "response", "schema": format["schema"], "strict": true}}
		}
	}
	if e != nil {
		return nil, e
	}
	out["messages"] = messages
	return out, nil
}
