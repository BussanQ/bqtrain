package agentcli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// Restrict Gemini-shaped requests to the same inference-only surface as
// the OpenAI/Anthropic clients. All returned calls are client-side calls.
func geminiMessages(body object) (object, error) {
	messages := []object{}
	invalid := errors.New("unsupported Gemini content")
	system := dict(body["systemInstruction"])
	if system == nil {
		system = dict(body["system_instruction"])
	}
	for _, part := range array(system["parts"]) {
		text, ok := dict(part)["text"].(string)
		if !ok {
			return nil, invalid
		}
		messages = append(messages, object{"role": "system", "content": text})
	}
	requests := map[string][]string{}
	for _, raw := range array(body["contents"]) {
		msg := dict(raw)
		role := "user"
		if msg["role"] == "model" {
			role = "assistant"
		}
		parts, calls := []object{}, []object{}
		for _, p := range array(msg["parts"]) {
			block := dict(p)
			if block["thought"] == true {
				continue
			}
			switch {
			case block["text"] != nil:
				parts = append(parts, object{"type": "text", "text": value(block, "text")})
			case block["inlineData"] != nil && role == "user":
				data := dict(block["inlineData"])
				if !strings.HasPrefix(value(data, "mimeType"), "image/") {
					return nil, invalid
				}
				parts = append(
					parts,
					object{
						"type":      "image_url",
						"image_url": object{"url": "data:" + value(data, "mimeType") + ";base64," + value(data, "data")},
					},
				)
			case block["functionCall"] != nil && role == "assistant":
				fn := dict(block["functionCall"])
				name, id := value(fn, "name"), value(fn, "id")
				if id == "" {
					id = fmt.Sprintf("call_%d_%d", len(messages), len(calls))
				}
				requests[name] = append(requests[name], id)
				args := dict(fn["args"])
				if args == nil {
					args = object{}
				}
				calls = append(
					calls,
					object{"type": "function", "id": id, "function": object{"name": name, "arguments": renderJSON(args)}},
				)
			case block["functionResponse"] != nil && role == "user":
				response := dict(block["functionResponse"])
				name, id := value(response, "name"), value(response, "id")
				if matches := requests[name]; len(matches) > 0 {
					at := 0
					if id != "" {
						at = slices.Index(matches, id)
						if at < 0 {
							return nil, invalid
						}
					}
					id = matches[at]
					requests[name] = slices.Delete(matches, at, at+1)
				}
				if id == "" {
					return nil, invalid
				}
				messages = append(
					messages,
					object{"role": "tool", "tool_call_id": id, "content": renderJSON(response["response"])},
				)
			default:
				return nil, invalid
			}
		}
		if len(parts) > 0 || len(calls) > 0 {
			row := object{"role": role, "content": nil}
			if len(parts) == 1 && parts[0]["type"] == "text" {
				row["content"] = parts[0]["text"]
			} else if len(parts) > 0 {
				row["content"] = parts
			}
			if len(calls) > 0 {
				row["tool_calls"] = calls
			}
			messages = append(messages, row)
		}
	}
	if len(messages) == 0 {
		return nil, invalid
	}
	args := object{"messages": messages}
	tools := []object{}
	for _, raw := range array(body["tools"]) {
		group := dict(raw)
		for _, v := range array(group["functionDeclarations"]) {
			def := dict(v)
			params := dict(def["parametersJsonSchema"])
			if params == nil {
				params = dict(def["parameters"])
			}
			if params == nil {
				params = object{"type": "object", "properties": object{}}
			}
			tools = append(
				tools,
				object{
					"type": "function",
					"function": object{
						"name":        def["name"],
						"description": value(def, "description"),
						"parameters":  geminiSchema(params),
					},
				},
			)
		}
	}
	if len(tools) > 0 {
		args["tools"] = tools
	}
	cfg := dict(body["generationConfig"])
	for k, name := range map[string]string{"temperature": "temperature", "topP": "top_p", "stopSequences": "stop", "maxOutputTokens": "max_tokens"} {
		if v := cfg[k]; v != nil {
			args[name] = v
		}
	}
	if cfg["responseMimeType"] == "application/json" {
		args["response_format"] = object{"type": "json_object"}
	}
	return args, nil
}
func geminiSchema(raw object) object {
	data := maps.Clone(raw)
	if typ := value(data, "type"); typ != "" {
		data["type"] = strings.ToLower(typ)
	}
	if items := dict(data["items"]); items != nil {
		data["items"] = geminiSchema(items)
	}
	if fields := dict(data["properties"]); fields != nil {
		props := object{}
		for name, v := range fields {
			if def := dict(v); def != nil {
				props[name] = geminiSchema(def)
			}
		}
		data["properties"] = props
	}
	return data
}
func (g *gateway) gemini(w http.ResponseWriter, r *http.Request, body object) {
	_, method, ok := strings.Cut(r.URL.Path, ":")
	if !ok || !slices.Contains([]string{"generateContent", "streamGenerateContent", "countTokens"}, method) {
		http.NotFound(w, r)
		return
	}
	args, e := geminiMessages(body)
	if e != nil {
		reject(w, 400, e.Error())
		return
	}
	stream := method == "streamGenerateContent"
	args["stream"] = stream
	g.tune(args, "/v1/chat/completions")
	if method == "countTokens" {
		total := (len([]rune(renderJSON(args))) + 2) / 3
		w.Header().Set("X-BQTrain-Estimated", "true")
		reply(w, 200, object{"totalTokens": total})
		return
	}
	res, e := g.target.request(r.Context(), "/chat/completions", args)
	if e != nil {
		reject(w, 502, "Inference unavailable")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		reject(w, 502, "Check the model and input")
		return
	}
	type partial struct {
		id, name string
		args     strings.Builder
	}
	calls := map[int]*partial{}
	var parts []object
	var usage object
	reason := "STOP"
	if stream {
		w.Header().Set("Content-Type", "text/event-stream")
	}
	send := func(final bool) bool {
		candidate := object{"index": 0, "content": object{"role": "model", "parts": parts}}
		data := object{"candidates": []object{candidate}, "modelVersion": g.target.Model}
		if final {
			candidate["finishReason"] = reason
			data["usageMetadata"] = object{
				"promptTokenCount":     integer(usage, "prompt_tokens"),
				"candidatesTokenCount": integer(usage, "completion_tokens"),
				"totalTokenCount":      integer(usage, "total_tokens"),
			}
		}
		if stream {
			if _, e := fmt.Fprintf(w, "data: %s\n\n", renderJSON(data)); e != nil {
				return false
			}
			return http.NewResponseController(w).Flush() == nil
		}
		reply(w, 200, data)
		return true
	}
	consume := func(packet object) bool {
		if packet["error"] != nil || array(packet["choices"]) == nil {
			return false
		}
		if u := dict(packet["usage"]); u != nil {
			usage = u
		}
		for _, raw := range array(packet["choices"]) {
			choice := dict(raw)
			if choice["finish_reason"] == "length" {
				reason = "MAX_TOKENS"
			}
			data := dict(choice["message"])
			if stream {
				data = dict(choice["delta"])
			}
			if text := value(data, "content"); text != "" {
				parts = append(parts, object{"text": text})
				if stream {
					if !send(false) {
						return false
					}
					parts = []object{}
				}
			}
			for i, rawCall := range array(data["tool_calls"]) {
				c := dict(rawCall)
				if c["index"] != nil {
					i = integer(c, "index")
				}
				if i < 0 || i >= 256 {
					return false
				}
				if calls[i] == nil {
					calls[i] = &partial{}
				}
				call := calls[i]
				if value(c, "id") != "" {
					call.id = value(c, "id")
				}
				fn := dict(c["function"])
				call.name += value(fn, "name")
				call.args.WriteString(value(fn, "arguments"))
			}
		}
		return true
	}
	src := io.LimitReader(res.Body, 32<<20)
	if stream {
		scan := bufio.NewScanner(src)
		scan.Buffer(make([]byte, 65536), 8<<20)
		complete := false
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			line = strings.TrimSpace(line)
			if line == "[DONE]" {
				complete = true
				break
			}
			var v object
			if json.Unmarshal([]byte(line), &v) != nil || !consume(v) {
				return
			}
		}
		if !complete {
			return
		}
	} else {
		var v object
		if json.NewDecoder(src).Decode(&v) != nil || !consume(v) {
			reject(w, 502, "Invalid completion")
			return
		}
	}
	for _, n := range slices.Sorted(maps.Keys(calls)) {
		call := calls[n]
		args := object{}
		if call.name == "" || call.args.Len() > 0 && json.Unmarshal([]byte(call.args.String()), &args) != nil {
			if !stream {
				reject(w, 502, "Invalid tool arguments")
			}
			return
		}
		parts = append(parts, object{"functionCall": object{"id": call.id, "name": call.name, "args": args}})
	}
	if parts == nil {
		parts = []object{}
	}
	send(true)
}
