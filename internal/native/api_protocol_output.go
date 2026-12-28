package native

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
	"time"
)

type protocolCall struct{ id, name, args string }
type protocolOutput struct {
	*clientProtocol
	w                            http.ResponseWriter
	stream                       bool
	model, id, messageID, finish string
	created                      int64
	usage                        M
	seq, bytes                   int
	text                         strings.Builder
	calls                        map[int]*protocolCall
	items                        []M
	writeErr                     error
}

func (p *protocolOutput) event(kind string, data M) {
	if !p.stream || p.writeErr != nil {
		return
	}
	data["type"] = kind
	if p.path == responsePath {
		data["sequence_number"] = p.seq
		p.seq++
	}
	_, p.writeErr = fmt.Fprintf(p.w, "event: %s\ndata: %s\n\n", kind, encode(data))
	if p.writeErr == nil {
		p.writeErr = http.NewResponseController(p.w).Flush()
	}
}

func (p *protocolOutput) tokens() M {
	input, output := num(p.usage, "prompt_tokens"), num(p.usage, "completion_tokens")
	u := M{"input_tokens": input, "output_tokens": output}
	if p.path == responsePath {
		u["total_tokens"] = input + output
		u["input_tokens_details"] = M{"cached_tokens": num(obj(p.usage["prompt_tokens_details"]), "cached_tokens")}
		u["output_tokens_details"] = M{
			"reasoning_tokens": num(obj(p.usage["completion_tokens_details"]), "reasoning_tokens"),
		}
	}
	return u
}
func (p *protocolOutput) response(status string) M {
	r := M{
		"id":                  p.id,
		"object":              "response",
		"status":              status,
		"model":               p.model,
		"created_at":          p.created,
		"error":               nil,
		"incomplete_details":  nil,
		"output":              p.items,
		"parallel_tool_calls": true,
		"tool_choice":         "auto",
		"tools":               []M{},
		"store":               false,
	}
	switch status {
	case "completed", "incomplete":
		r["usage"] = p.tokens()
		r["completed_at"] = time.Now().Unix()
		if status == "incomplete" {
			r["incomplete_details"] = M{"reason": "max_output_tokens"}
		}
	case "failed":
		r["error"] = M{"code": "server_error", "message": "Inference interrupted"}
	}
	return r
}

func (p *protocolOutput) message(reason any) M {
	return M{
		"id":            p.id,
		"type":          "message",
		"role":          "assistant",
		"model":         p.model,
		"content":       p.items,
		"usage":         p.tokens(),
		"stop_reason":   reason,
		"stop_sequence": nil,
	}
}
func (p *protocolOutput) start() {
	if !p.stream {
		return
	}
	p.w.Header().Set("Content-Type", "text/event-stream")
	p.w.Header().Set("X-Accel-Buffering", "no")
	if p.path == messagePath {
		p.event("message_start", M{"message": p.message(nil)})
	} else {
		p.event("response.created", M{"response": p.response("in_progress")})
		p.event("response.in_progress", M{"response": p.response("in_progress")})
	}
}
func (p *protocolOutput) textFragment(text string) {
	if text == "" {
		return
	}
	if p.text.Len() == 0 {
		if p.path == messagePath {
			p.event("content_block_start", M{"index": 0, "content_block": M{"type": "text", "text": ""}})
		} else {
			p.event("response.output_item.added", M{"output_index": 0, "item": M{"id": p.messageID, "type": "message", "status": "in_progress", "role": "assistant", "content": []M{}}})
			p.event("response.content_part.added", M{"item_id": p.messageID, "output_index": 0, "content_index": 0, "part": M{"type": "output_text", "text": "", "annotations": []M{}, "logprobs": []M{}}})
		}
	}
	p.text.WriteString(text)
	if p.path == messagePath {
		p.event("content_block_delta", M{"index": 0, "delta": M{"type": "text_delta", "text": text}})
	} else {
		p.event("response.output_text.delta", M{"item_id": p.messageID, "output_index": 0, "content_index": 0, "delta": text, "logprobs": []M{}})
	}
}
func (p *protocolOutput) flushText() {
	if p.text.Len() == 0 {
		return
	}
	text := p.text.String()
	if p.path == messagePath {
		p.items = append(p.items, M{"type": "text", "text": text})
		p.event("content_block_stop", M{"index": 0})
	} else {
		part := M{"type": "output_text", "text": text, "annotations": []M{}, "logprobs": []M{}}
		item := M{"id": p.messageID, "type": "message", "role": "assistant", "status": "completed", "content": []M{part}}
		if p.finish == "length" {
			item["status"] = "incomplete"
		}
		p.event("response.output_text.done", M{"item_id": p.messageID, "output_index": 0, "content_index": 0, "text": text, "logprobs": []M{}})
		p.event("response.content_part.done", M{"item_id": p.messageID, "output_index": 0, "content_index": 0, "part": part})
		p.event("response.output_item.done", M{"output_index": 0, "item": item})
		p.items = append(p.items, item)
	}
}

func (p *protocolOutput) flushCall(c *protocolCall) error {
	if c.id == "" {
		c.id = "call_" + randomID()
	}
	if c.args == "" {
		c.args = "{}"
	}
	var input M
	if json.Unmarshal([]byte(c.args), &input) != nil || input == nil || !mcpName.MatchString(c.name) || len(c.id) > 256 {
		return errClientProtocol
	}
	i := len(p.items)
	if p.path == messagePath {
		tool := M{"type": "tool_use", "id": c.id, "name": c.name, "input": M{}}
		p.event("content_block_start", M{"index": i, "content_block": tool})
		p.event("content_block_delta", M{"index": i, "delta": M{"type": "input_json_delta", "partial_json": c.args}})
		p.event("content_block_stop", M{"index": i})
		tool["input"] = input
		p.items = append(p.items, tool)
		return nil
	}
	id := "fc_" + randomID()
	kind, field, payload := "function_call", "arguments", c.args
	if p.custom[c.name] {
		var ok bool
		payload, ok = input["input"].(string)
		if !ok {
			return errClientProtocol
		}
		kind, field = "custom_tool_call", "input"
	}
	item := M{"type": kind, "id": id, "call_id": c.id, "name": c.name, field: ""}
	if kind == "function_call" {
		item["status"] = "in_progress"
	}
	p.event("response.output_item.added", M{"output_index": i, "item": item})
	prefix := "response." + kind + "_" + field
	p.event(prefix+".delta", M{"item_id": id, "output_index": i, "delta": payload})
	p.event(prefix+".done", M{"item_id": id, "output_index": i, field: payload, "name": c.name})
	item[field] = payload
	if kind == "function_call" {
		item["status"] = "completed"
	}
	p.event("response.output_item.done", M{"output_index": i, "item": item})
	p.items = append(p.items, item)
	return nil
}
func (p *protocolOutput) consume(body M) error {
	if body["error"] != nil || list(body["choices"]) == nil {
		return errClientProtocol
	}
	if stats, ok := body["usage"].(M); ok {
		p.usage = stats
	}
	choices := list(body["choices"])
	if len(choices) == 0 && p.stream {
		return nil
	}
	if len(choices) != 1 {
		return errClientProtocol
	}
	choice := obj(choices[0])
	key := "message"
	if p.stream {
		key = "delta"
	}
	data := obj(choice[key])
	if reason := str(choice, "finish_reason"); reason != "" {
		p.finish = reason
	}
	p.bytes += len(encode(data))
	if p.bytes > 32<<20 {
		return errClientProtocol
	}
	p.textFragment(str(data, "content"))
	for n, raw := range list(data["tool_calls"]) {
		t := obj(raw)
		if t["index"] != nil {
			n = num(t, "index")
		}
		if n < 0 || n >= 256 {
			return errClientProtocol
		}
		if p.calls[n] == nil {
			p.calls[n] = &protocolCall{}
		}
		c := p.calls[n]
		if id := str(t, "id"); id != "" && id != c.id {
			c.id += id
		}
		f := obj(t["function"])
		if name := str(f, "name"); name != "" && name != c.name {
			c.name += name
		}
		c.args += str(f, "arguments")
		if len(c.args) > 2<<20 || len(c.name) > 100 || len(c.id) > 256 {
			return errClientProtocol
		}
	}
	return p.writeErr
}

func (p *protocolOutput) read(source io.Reader) error {
	if !p.stream {
		var obj M
		if json.NewDecoder(io.LimitReader(source, 32<<20)).Decode(&obj) != nil {
			return errClientProtocol
		}
		return p.consume(obj)
	}
	scan := bufio.NewScanner(source)
	scan.Buffer(make([]byte, 65536), 16<<20)
	for scan.Scan() {
		value, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if value == "[DONE]" {
			return nil
		}
		var chunk M
		if json.Unmarshal([]byte(value), &chunk) != nil {
			return errClientProtocol
		}
		if err := p.consume(chunk); err != nil {
			return err
		}
	}
	return errors.New("incomplete stream")
}
func (p *protocolOutput) complete() error {
	if p.finish == "error" || p.bytes == 0 {
		return errClientProtocol
	}
	p.flushText()
	for _, n := range slices.Sorted(maps.Keys(p.calls)) {
		if e := p.flushCall(p.calls[n]); e != nil {
			return e
		}
	}
	if p.path == messagePath {
		reason := "end_turn"
		if p.finish == "length" {
			reason = "max_tokens"
		} else if len(p.calls) > 0 {
			reason = "tool_use"
		}
		if p.stream {
			p.event("message_delta", M{"delta": M{"stop_reason": reason, "stop_sequence": nil}, "usage": p.tokens()})
			p.event("message_stop", M{})
		} else {
			respond(p.w, 200, p.message(reason))
		}
	} else {
		status := "completed"
		if p.finish == "length" {
			status = "incomplete"
		}
		if p.stream {
			p.event("response."+status, M{"response": p.response(status)})
		} else {
			respond(p.w, 200, p.response(status))
		}
	}
	return p.writeErr
}
func (p *clientProtocol) write(w http.ResponseWriter, source io.Reader, model string, stream bool) (M, bool) {
	out := &protocolOutput{
		clientProtocol: p,
		w:              w,
		model:          model,
		stream:         stream,
		created:        time.Now().Unix(),
		id:             "resp_" + randomID(),
		messageID:      "msg_" + randomID(),
		items:          []M{},
		calls:          map[int]*protocolCall{},
	}
	if p.path == messagePath {
		out.id = out.messageID
	}
	out.start()
	if out.read(source) == nil && out.complete() == nil {
		return out.usage, true
	}
	if !stream {
		apiError(w, 502, "engine_error", "Invalid model response")
	} else if p.path == messagePath {
		out.event("error", M{"error": M{"type": "api_error", "message": "Inference interrupted"}})
	} else {
		out.event("response.failed", M{"response": out.response("failed")})
	}
	return out.usage, false
}
