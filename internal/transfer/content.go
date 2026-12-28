package transfer

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

func obj(v any) Object { m, _ := v.(Object); return m }
func list(v any) []any { a, _ := v.([]any); return a }
func text(m Object, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	return ""
}
func first(m Object, keys ...string) any {
	for _, k := range keys {
		if v := m[k]; v != nil {
			return v
		}
	}
	return nil
}
func decoded(v any) any {
	if b, ok := v.([]byte); ok {
		v = string(b)
	}
	s, ok := v.(string)
	if !ok {
		return v
	}
	data := strings.TrimSpace(s)
	if data != "" && (data[0] == '{' || data[0] == '[') {
		var value any
		if json.Unmarshal([]byte(data), &value) == nil {
			return value
		}
	}
	return s
}
func timestamp(v any) int64 {
	var n float64
	switch x := v.(type) {
	case float64:
		n = x
	case int:
		n = float64(x)
	case int64:
		n = float64(x)
	case time.Time:
		return x.UnixMilli()
	case string:
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05.999999999", "2006-01-02 15:04:05"} {
			if t, e := time.Parse(layout, x); e == nil {
				return t.UnixMilli()
			}
		}
		n, _ = strconv.ParseFloat(x, 64)
	}
	if n <= 0 || n > 9e18 {
		return 0
	}
	for n > 1e14 {
		n /= 1000
	}
	if n > 1e9 && n < 1e11 {
		n *= 1000
	}
	return int64(n)
}

func imagePart(value, typ string) Object {
	raw := value
	if prefix, data, url := strings.Cut(value, ";base64,"); url {
		if !strings.HasPrefix(prefix, "data:image/") {
			return nil
		}
		typ = strings.TrimPrefix(prefix, "data:")
		raw = data
	}
	if len(raw) > 16<<20 || raw == "" {
		return nil
	}
	if typ != "" && typ != "image/png" && typ != "image/jpeg" && typ != "image/jpg" && typ != "image/webp" &&
		typ != "image/gif" {
		return nil
	}
	data, e := base64.StdEncoding.DecodeString(raw)
	if e != nil {
		return nil
	}
	cfg, kind, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 ||
		cfg.Width*cfg.Height > 24000000 {
		return nil
	}
	return Object{"type": "image", "image": "data:image/" + kind + ";base64," + raw}
}

func plain(value any) string {
	if value == nil {
		return ""
	}
	if s, ok := value.(string); ok {
		return s
	}
	if fields := obj(value); fields != nil {
		if s := text(fields, "text", "output", "content", "result"); s != "" {
			return s
		}
	}
	b, _ := json.Marshal(value)
	return string(b)
}

type transcript struct {
	t     Thread
	ids   map[string]bool
	tools map[string]Object
}

func newTranscript(id string) transcript {
	return transcript{t: Thread{ID: id}, ids: map[string]bool{}, tools: map[string]Object{}}
}

func (b *transcript) call(row Object) Object {
	name := text(row, "name", "toolName", "tool_name", "tool", "function_name")
	args := first(row, "input", "args", "arguments", "parameters", "function_arguments", "argsText")
	if f := obj(row["function"]); f != nil {
		name = text(f, "name")
		args = f["arguments"]
	}
	if st := obj(row["state"]); st != nil {
		args = st["input"]
	}
	if name == "" {
		return nil
	}
	id := text(row, "toolCallId", "call_id", "callID", "tool_use_id", "tool_call_id", "id")
	if id == "" {
		id = ID(b.t.ID, name, fmt.Sprint(len(b.tools)))
	}
	part := Object{
		"type":       "tool-call",
		"toolName":   Short(name, 128),
		"toolCallId": Short(id, 256),
		"pending":    false,
		"args":       decoded(args),
	}
	if result := first(row, "result", "output"); result != nil {
		part["result"] = plain(result)
	}
	if x := obj(row["state"]); x != nil {
		part["result"] = plain(first(x, "output", "error"))
		part["isError"] = x["status"] == "error"
	}
	if row["isError"] == true || row["is_error"] == true {
		part["isError"] = true
	}
	b.tools[id] = part
	return part
}
func (b *transcript) result(row Object) {
	id := text(row, "toolCallId", "call_id", "callID", "tool_use_id", "tool_call_id", "toolCallRequestId", "id")
	if call := b.tools[id]; call != nil {
		call["result"] = plain(first(row, "content", "result", "output", "response", "data", "text"))
		call["isError"] = row["is_error"] == true || row["isError"] == true
	}
}
func (b *transcript) parts(value any, depth int) []Object {
	if depth > 9 || value == nil {
		return nil
	}
	if v, ok := value.(string); ok {
		if strings.TrimSpace(v) != "" {
			return []Object{{"type": "text", "text": v}}
		}
		return nil
	}
	if array := list(value); array != nil {
		var out []Object
		for _, piece := range array {
			out = append(out, b.parts(piece, depth+1)...)
		}
		return out
	}
	o := obj(value)
	if len(o) == 0 || o["ignored"] == true || o["synthetic"] == true {
		return nil
	}
	kind := text(o, "type", "kind")
	switch kind {
	case "tool_use", "tool-call", "toolCall", "function_call", "toolCallRequest", "tool", "tool_call":
		if t := b.call(o); t != nil {
			return []Object{t}
		}
	case "tool_result", "toolResult", "toolCallResult", "function_call_output", "functionResponse":
		b.result(o)
	case "image", "image_url", "input_image", "file":
		data := text(o, "image", "image_url", "url", "data")
		typ := text(o, "mimeType", "mime", "media_type")
		if source := obj(o["source"]); source != nil {
			data = text(source, "data")
			typ = text(source, "media_type")
		}
		if link := obj(o["image_url"]); link != nil {
			data = text(link, "url")
		}
		if part := imagePart(data, typ); part != nil {
			return []Object{part}
		}
		if kind == "file" && strings.HasPrefix(typ, "video/") && len(data) < 32<<20 && len(data) > 0 {
			if _, e := base64.StdEncoding.DecodeString(data); e == nil {
				return []Object{{"type": "file", "data": data, "mimeType": typ}}
			}
		}
	case "audio", "input_audio":
		a := obj(first(o, "audio", "input_audio"))
		typ, raw := text(a, "format"), text(a, "data")
		if typ != "" && len(typ) < 25 && raw != "" && len(raw) < 16<<20 {
			if _, e := base64.StdEncoding.DecodeString(raw); e == nil {
				return []Object{{"type": "audio", "audio": Object{"data": raw, "format": typ}}}
			}
		}
	case "input_text", "output_text", "text", "content", "contentBlock", "textContent", "message", "multiStep", "":
		return b.parts(first(o, "text", "content", "value", "parts", "steps", "contentBlock", "message"), depth+1)
	}
	return nil
}
func (b *transcript) message(row Object, at int64) {
	role := text(row, "role", "author")
	switch role {
	case "human":
		role = "user"
	case "model", "gemini", "ai", "bot":
		role = "assistant"
	case "tool", "toolResult", "function":
		b.result(row)
		return
	case "bashExecution":
		if call := b.call(Object{"name": "terminal", "input": Object{"command": row["command"]}, "result": row["output"]}); call != nil {
			b.add("assistant", row, []Object{call}, at)
		}
		return
	case "user", "assistant":
	default:
		return
	}
	parts := b.parts(first(row, "content", "parts", "text", "message", "steps"), 0)
	for _, v := range list(first(row, "tool_calls", "toolCalls")) {
		if call := b.call(obj(v)); call != nil {
			parts = append(parts, call)
		}
	}
	for _, v := range list(row["images"]) {
		if s, ok := v.(string); ok {
			if img := imagePart(s, ""); img != nil {
				parts = append(parts, img)
			}
		} else {
			parts = append(parts, b.parts(v, 0)...)
		}
	}
	if role == "user" {
		for _, a := range list(row["attachments"]) {
			parts = append(parts, b.parts(obj(a)["content"], 0)...)
		}
	}
	if len(parts) > 0 {
		b.add(role, row, parts, at)
	}
}

func (b *transcript) add(role string, row Object, parts []Object, at int64) {
	if len(b.t.Messages) > 100000 {
		return
	}
	if t := timestamp(first(row, "createdAt", "timestamp", "created", "created_at", "time_created", "time")); t > 0 {
		at = t
	}
	id := text(row, "uuid", "id", "message_uid")
	if id == "" {
		id = fmt.Sprint(len(b.t.Messages))
	}
	for b.ids[id] {
		id = ID(id, fmt.Sprint(len(b.t.Messages)))
	}
	parent := text(row, "parentId", "parent_id", "parentUuid", "logicalParentUuid")
	if parent == "" || !b.ids[parent] {
		if k := len(b.t.Messages); k > 0 {
			parent = b.t.Messages[k-1].ID
		} else {
			parent = ""
		}
	}
	b.ids[id] = true
	b.t.Messages = append(b.t.Messages, Message{ID: id, Parent: parent, Role: role, At: at, Parts: parts})
	if model := text(row, "model", "modelId", "model_id"); model != "" {
		b.t.Model = model
	}
}
