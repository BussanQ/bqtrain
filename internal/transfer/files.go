package transfer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

func eachLine(data []byte, fn func(Object) bool) {
	scan := bufio.NewScanner(bytes.NewReader(data))
	scan.Buffer(make([]byte, 65536), MaxSourceFile)
	for scan.Scan() {
		var row Object
		if json.Unmarshal(scan.Bytes(), &row) == nil && row != nil && !fn(row) {
			return
		}
	}
}
func (i *Index) titleIndex(root *os.Root) {
	data, e := read(root, "session_index.jsonl", 16<<20)
	if e != nil {
		return
	}
	eachLine(data, func(row Object) bool {
		if id := text(row, "id", "thread_id"); id != "" {
			if title := text(row, "thread_name", "title", "name"); title != "" {
				i.titles[id] = title
			}
		}
		return len(i.titles) < MaxSessions*2
	})
}
func (b *transcript) records(rows []any) {
	for _, raw := range rows {
		row := obj(raw)
		if row == nil {
			continue
		}
		at := timestamp(first(row, "timestamp", "createdAt", "created_at"))
		if versions := list(row["versions"]); len(versions) > 0 {
			idx := 0
			if n, ok := row["currentlySelected"].(float64); ok && n >= 0 && n < float64(len(versions)) {
				idx = int(n)
			}
			v := obj(versions[idx])
			for _, k := range []string{"role", "id", "timestamp", "createdAt"} {
				if v != nil && v[k] == nil {
					v[k] = row[k]
				}
			}
			row = v
		}
		if row["role"] == nil {
			switch text(row, "type") {
			case "user", "assistant", "gemini", "model", "tool":
				row["role"] = row["type"]
			}
		}
		b.message(row, at)
	}
}
func cursorText(b *transcript, raw string) {
	var role string
	var content []string
	flush := func() {
		if role != "" && len(content) > 0 {
			b.message(Object{"role": role, "content": strings.TrimSpace(strings.Join(content, "\n"))}, 0)
		}
		content = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		key := strings.ToLower(strings.TrimSpace(line))
		if key == "user:" || key == "assistant:" {
			flush()
			role = strings.TrimSuffix(key, ":")
		} else {
			content = append(content, line)
		}
	}
	flush()
}

var cursorQuestion = regexp.MustCompile(`(?s)<user_query>(.*?)</user_query>`)

func (i *Index) parse(ctx context.Context, root *os.Root, name string, data []byte) (Thread, string) {
	key := i.Source.Key
	b := newTranscript(ID(key, relativeKey(name)))
	group := ""
	if key == "codex" {
		b.t.Archived = strings.HasPrefix(filepath.ToSlash(name), "archived_sessions/")
	}
	if key == "cursor" || key == "claude" {
		path := strings.Split(filepath.ToSlash(name), "/")
		if len(path) > 2 {
			group = path[1]
		}
	}
	if key == "jan" {
		if metadata, e := read(root, filepath.Join(filepath.Dir(name), "thread.json"), 2<<20); e == nil {
			var meta Object
			if json.Unmarshal(metadata, &meta) == nil {
				b.t.Title = text(meta, "title", "name")
				b.t.Model = text(meta, "model")
				b.t.Updated = timestamp(first(meta, "updated", "updated_at"))
			}
		}
	}
	if key == "gemini" {
		group = filepath.Base(filepath.Dir(filepath.Dir(name)))
		if raw, e := read(root, filepath.Join("tmp", group, ".project_root"), 4096); e == nil {
			group = strings.TrimSpace(string(raw))
		}
	}
	if key == "cursor" && strings.HasSuffix(name, ".txt") {
		cursorText(&b, string(data))
	} else if strings.HasSuffix(name, ".json") {
		var doc Object
		if json.Unmarshal(data, &doc) != nil {
			return Thread{}, ""
		}
		b.t.Title = text(doc, "title", "summary", "name")
		b.t.Updated = timestamp(first(doc, "lastUpdated", "userLastMessagedAt", "updatedAt"))
		b.records(list(doc["messages"]))
	} else {
		events := newTranscript(b.t.ID)
		var gemini []any
		eachLine(data, func(row Object) bool {
			if ctx.Err() != nil {
				return false
			}
			kind := text(row, "type", "kind")
			at := timestamp(first(row, "timestamp", "created_at", "createdAt", "time"))
			msg := obj(row["message"])
			switch key {
			case "codex":
				p := obj(row["payload"])
				switch kind {
				case "session_meta":
					if id := text(p, "id", "thread_id"); id != "" {
						b.t.ID = ID(key, id)
						b.t.Title = i.titles[id]
					}
					group = text(p, "cwd")
				case "turn_context":
					if model := text(p, "model"); model != "" {
						b.t.Model = model
					}
				case "response_item":
					switch p["type"] {
					case "message":
						b.message(p, at)
					case "function_call", "custom_tool_call":
						if call := b.call(p); call != nil {
							b.add("assistant", p, []Object{call}, at)
						}
					case "function_call_output", "custom_tool_call_output":
						b.result(p)
					}
				case "event_msg":
					switch p["type"] {
					case "user_message":
						p["role"] = "user"
						events.message(p, at)
					case "agent_message":
						p["role"] = "assistant"
						events.message(p, at)
					}
				}
			case "claude", "cursor":
				if row["isMeta"] == true || row["isSidechain"] == true {
					return true
				}
				if cwd := text(row, "cwd"); cwd != "" {
					group = cwd
				}
				if title := text(row, "customTitle", "aiTitle"); title != "" {
					b.t.Title = title
				}
				if msg == nil {
					msg = row
				}
				if r := text(row, "role", "type"); msg["role"] == nil && (r == "user" || r == "assistant") {
					msg["role"] = r
				}
				for _, k := range []string{"uuid", "parentUuid", "logicalParentUuid"} {
					if row[k] != nil {
						msg[k] = row[k]
					}
				}
				b.message(msg, at)
			case "pi":
				switch kind {
				case "session":
					group = text(row, "cwd")
				case "session_info":
					b.t.Title = text(row, "name")
				case "message":
					if msg != nil {
						msg["id"], msg["parentId"] = row["id"], row["parentId"]
						b.message(msg, at)
					}
				}
			case "gemini":
				if title := text(row, "summary", "title"); title != "" {
					b.t.Title = title
				}
				if ids := list(row["removeIds"]); len(ids) > 0 {
					gemini = slices.DeleteFunc(gemini, func(item any) bool { return slices.Contains(ids, obj(item)["id"]) })
				}
				if updates := list(row["updates"]); updates != nil {
					gemini = append(gemini, updates...)
				}
				if msgs := list(row["messages"]); msgs != nil {
					gemini = msgs
				}
				if msg != nil {
					gemini = append(gemini, msg)
				} else if row["content"] != nil {
					gemini = append(gemini, row)
				}
			case "dsh":
				if n, _ := row["delegationDepth"].(float64); n > 0 || row["origin"] == "subagent" {
					return true
				}
				p := obj(row["data"])
				if p == nil {
					p = row
				}
				if cwd := text(p, "cwd"); cwd != "" {
					group = cwd
				}
				switch kind {
				case "session/title":
					b.t.Title = text(p, "title", "text")
				case "user/message", "assistant/message":
					role, _, _ := strings.Cut(kind, "/")
					if nested := obj(p["message"]); nested != nil {
						p = nested
					}
					p["role"] = role
					b.message(p, at)
				case "tool/result":
					b.result(p)
				default:
					if msg != nil {
						b.message(msg, at)
					} else {
						b.message(p, at)
					}
				}
			default:
				b.message(row, at)
			}
			return true
		})
		if key == "gemini" {
			b.records(gemini)
		}
		if key == "codex" && len(b.t.Messages) == 0 {
			b.t.Messages = events.t.Messages
		}
	}
	if key == "cursor" {
		for _, m := range b.t.Messages {
			if m.Role != "user" {
				continue
			}
			for _, part := range m.Parts {
				if match := cursorQuestion.FindStringSubmatch(text(part, "text")); len(match) > 1 {
					part["text"] = strings.TrimSpace(match[1])
				}
			}
		}
	}
	return b.t, group
}
func relativeKey(name string) string {
	p := filepath.ToSlash(name)
	p = strings.TrimSuffix(strings.TrimSuffix(p, ".zst"), ".zstd")
	return p
}
