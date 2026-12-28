package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"bqtrain/internal/recipe"
)

type toolRequest map[string]M

func declaredFunctions(value any) (toolRequest, error) {
	tools := toolRequest{}
	var all []M
	if value == nil {
		return tools, nil
	}
	if json.Unmarshal([]byte(encode(value)), &all) != nil || len(all) > 128 {
		return nil, unsupportedTools
	}
	for _, row := range all {
		f := obj(row["function"])
		name := str(f, "name")
		if row["type"] != "function" || name == "" || len(name) > 128 || tools[name] != nil {
			return nil, unsupportedTools
		}
		tools[name] = obj(f["parameters"])
	}
	return tools, nil
}

func parseXMLFunction(text string, tools toolRequest) (string, M, error) {
	body, ok := strings.CutPrefix(text, "<function=")
	if !ok {
		return "", nil, badReply
	}
	name, body, ok := strings.Cut(body, ">")
	if !ok || tools[name] == nil {
		return "", nil, badReply
	}
	body, ok = strings.CutSuffix(body, "</function>")
	if !ok {
		return "", nil, badReply
	}
	args := M{}
	props := obj(tools[name]["properties"])
	for strings.TrimSpace(body) != "" {
		part, ok := strings.CutPrefix(strings.TrimSpace(body), "<parameter=")
		if !ok {
			return "", nil, badReply
		}
		key, s, ok := strings.Cut(part, ">")
		if _, duplicate := args[key]; !ok || duplicate || key == "" || len(key) > 128 {
			return "", nil, badReply
		}
		value, rest, ok := strings.Cut(s, "</parameter>")
		if !ok {
			return "", nil, badReply
		}
		value = strings.TrimSuffix(strings.TrimPrefix(value, "\n"), "\n")
		body = rest
		var v any
		kind := str(obj(props[key]), "type")
		if kind == "" || kind == "string" {
			v = value
		} else if json.Unmarshal([]byte(value), &v) != nil {
			return "", nil, badReply
		}
		args[key] = v
	}
	return name, args, nil
}

// Convert only a complete, standalone function frame. Prose, quoted
// examples, markdown blocks and arbitrary JSON must not trigger a tool.
func workerCalls(text string, tools toolRequest) ([]any, error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "<tool_call>") && !strings.HasPrefix(text, "<|python_tag|>") {
		return nil, nil
	}
	calls := []any{}
	for text != "" {
		if len(calls) >= 64 {
			return nil, badReply
		}
		part := ""
		if payload, ok := strings.CutPrefix(text, "<|python_tag|>"); ok {
			part = payload
			text = ""
		} else {
			payload, ok := strings.CutPrefix(text, "<tool_call>")
			if !ok {
				return nil, badReply
			}
			var found bool
			part, text, found = strings.Cut(payload, "</tool_call>")
			if !found {
				return nil, badReply
			}
			text = strings.TrimSpace(text)
		}
		if len(part) > 32768 {
			return nil, badReply
		}
		part = strings.TrimSpace(part)
		var name string
		var args M
		if strings.HasPrefix(part, "<function=") {
			var e error
			name, args, e = parseXMLFunction(part, tools)
			if e != nil {
				return nil, e
			}
		} else {
			var f M
			if json.Unmarshal([]byte(part), &f) != nil {
				return nil, badReply
			}
			name = str(f, "name")
			raw := f["arguments"]
			if raw == nil {
				raw = f["parameters"]
			}
			if encoded, ok := raw.(string); ok {
				if json.Unmarshal([]byte(encoded), &args) != nil {
					return nil, badReply
				}
			} else {
				args, _ = raw.(M)
			}
		}
		if tools[name] == nil || args == nil {
			return nil, badReply
		}
		calls = append(
			calls,
			M{
				"id":       "call_" + randomID()[:24],
				"type":     "function",
				"function": M{"name": name, "arguments": encode(args)},
			},
		)
	}
	return calls, nil
}

func workerStructured(text string, format M) (string, error) {
	clean := strings.TrimSpace(text)
	if strings.HasPrefix(clean, "```json\n") && strings.HasSuffix(clean, "```") {
		clean = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(clean, "```json\n"), "```"))
	}
	var result any
	if json.Unmarshal([]byte(clean), &result) != nil {
		return "", errors.New("模型未返回完整 JSON")
	}
	if format["type"] == "json_schema" {
		schema := obj(obj(format["json_schema"])["schema"])
		if len(encode(schema)) > 128<<10 {
			return "", errors.New("结构化输出约束过大")
		}
		check, e := recipe.CompileLocalSchema(schema)
		if e != nil || check.Validate(result) != nil {
			return "", errors.New("响应不符合所需的 JSON Schema")
		}
	} else if _, ok := result.(M); !ok {
		return "", errors.New("需要 JSON 对象")
	}
	return clean, nil
}

// Text workers have no authority to invoke anything. Go adapts their
// responses to OpenAI-compatible calls. The agent loop still validates the
// exact schema, target scope and approval before each native invocation.
func (srv *server) workerCompletion(ctx context.Context, body M) (*http.Response, error) {
	request := maps.Clone(body)
	format := obj(body["response_format"])
	if format["type"] == "json_schema" || format["type"] == "json_object" {
		prompt := "Return only a valid JSON object. No markdown or explanation."
		if format["type"] == "json_schema" {
			schema := obj(obj(format["json_schema"])["schema"])
			if len(schema) == 0 || len(encode(schema)) > 128<<10 {
				return nil, badReply
			}
			prompt = "Return only JSON matching this schema, without markdown: " + encode(schema)
		}
		messages := append([]any{}, list(request["messages"])...)
		if len(messages) > 0 && obj(messages[0])["role"] == "system" {
			system := maps.Clone(obj(messages[0]))
			if value, ok := system["content"].(string); ok {
				system["content"] = value + "\n" + prompt
			} else {
				system["content"] = append(append([]any{}, list(system["content"])...), M{"type": "text", "text": prompt})
			}
			messages[0] = system
		} else {
			messages = append([]any{M{"role": "system", "content": prompt}}, messages...)
		}
		request["messages"] = messages
		delete(request, "response_format")
	}
	tools, e := declaredFunctions(body["tools"])
	if e != nil {
		return nil, e
	}
	if body["tool_choice"] == "none" {
		tools = nil
		delete(request, "tools")
	}
	if len(tools) > 0 && !srv.tools {
		return nil, unsupportedTools
	}
	request["stream"] = false
	res, e := srv.doRaw(ctx, "/v1/chat/completions", request)
	if e != nil || res.StatusCode != 200 {
		return res, e
	}
	defer res.Body.Close()
	var data M
	if json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&data) != nil || len(list(data["choices"])) != 1 {
		return nil, badReply
	}
	choice := obj(list(data["choices"])[0])
	message := obj(choice["message"])
	text := str(message, "content")
	if len(tools) > 0 {
		calls, e := workerCalls(text, tools)
		if e != nil {
			return nil, e
		}
		forced := str(obj(obj(body["tool_choice"])["function"]), "name")
		if len(calls) == 0 && (forced != "" || body["tool_choice"] == "required") {
			return nil, errors.New("模型没有生成指定的工具调用")
		}
		if len(calls) > 0 {
			if choice["finish_reason"] == "length" || len(calls) > 1 && body["parallel_tool_calls"] == false {
				return nil, badReply
			}
			for _, call := range calls {
				if forced != "" && obj(obj(call)["function"])["name"] != forced {
					return nil, badReply
				}
			}
			message["tool_calls"], message["content"], choice["finish_reason"] = calls, nil, "tool_calls"
		}
	}
	if message["tool_calls"] == nil && (format["type"] == "json_schema" || format["type"] == "json_object") {
		value, e := workerStructured(text, format)
		if e != nil {
			return nil, e
		}
		message["content"] = value
	}
	var out bytes.Buffer
	if body["stream"] == true {
		res.Header.Set("Content-Type", "text/event-stream")
		for idx, v := range list(message["tool_calls"]) {
			obj(v)["index"] = idx
		}
		delete(choice, "message")
		choice["delta"] = message
		data["object"] = "chat.completion.chunk"
		if obj(body["stream_options"])["include_usage"] != true {
			delete(data, "usage")
		}
		fmt.Fprintf(&out, "data: %s\n\ndata: [DONE]\n\n", encode(data))
	} else {
		out.WriteString(encode(data))
	}
	res.Header.Del("Content-Length")
	res.ContentLength = int64(out.Len())
	res.Body = io.NopCloser(&out)
	return res, nil
}
