package transfer

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

type snapshot struct {
	ctx    context.Context
	db     *sql.DB
	tables map[string]map[string]bool
}

func copyDatabase(ctx context.Context, root *os.Root, name, output string) error {
	type entry struct {
		file *os.File
		info fs.FileInfo
		name string
	}
	var copied []entry
	size := int64(0)
	for _, suffix := range []string{"", "-wal"} {
		f, e := regular(root, name+suffix, 2<<30)
		if suffix != "" && errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			return fs.ErrInvalid
		}
		defer f.Close()
		st, e := f.Stat()
		if e != nil || st.Size() < 0 || size+st.Size() > 2<<30 {
			return fs.ErrInvalid
		}
		size += st.Size()
		copied = append(copied, entry{f, st, name + suffix})
		target, e := os.OpenFile(output+suffix, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		remaining := st.Size()
		for remaining > 0 {
			if e = ctx.Err(); e != nil {
				break
			}
			n := min(remaining, 4<<20)
			if _, e = io.CopyN(target, f, n); e != nil {
				break
			}
			remaining -= n
		}
		closed := target.Close()
		if e != nil {
			return e
		}
		if closed != nil {
			return closed
		}
	}
	for _, f := range copied {
		st, e := root.Lstat(f.name)
		if e != nil || !os.SameFile(st, f.info) || st.Size() != f.info.Size() || !st.ModTime().Equal(f.info.ModTime()) {
			return errors.New("历史数据库正在写入，请等待写入完成后重试")
		}
	}
	return nil
}

// SQL identifiers below come only from the adapters' fixed tables and
// column lists. Never query a view or discover arbitrary user databases.
func (s *snapshot) columns(table string) map[string]bool {
	if m, ok := s.tables[table]; ok {
		return m
	}
	cols := map[string]bool{}
	s.tables[table] = cols
	var script string
	if s.db.QueryRowContext(s.ctx, "SELECT sql FROM sqlite_master WHERE type='table' AND name=?", table).
		Scan(&script) !=
		nil ||
		!strings.HasPrefix(strings.ToUpper(strings.TrimSpace(script)), "CREATE TABLE") {
		return cols
	}
	rows, e := s.db.QueryContext(s.ctx, "SELECT name FROM pragma_table_info(?)", table)
	if e != nil {
		return cols
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil {
			cols[name] = true
		}
	}
	return cols
}
func (s *snapshot) selectRows(table, fields, key string, id any, order ...string) ([]Object, error) {
	cols := s.columns(table)
	names, selects := []string{}, []string{}
	for _, f := range strings.Fields(fields) {
		if cols[f] {
			names = append(names, f)
			selects = append(selects, `"`+f+`"`)
		}
	}
	if len(names) == 0 || key != "" && !cols[key] {
		return nil, fs.ErrInvalid
	}
	query := `SELECT ` + strings.Join(selects, ",") + ` FROM "` + table + `"`
	args := []any{}
	if key != "" {
		query += ` WHERE "` + key + `"=?`
		args = append(args, id)
	}
	sort := []string{}
	for _, f := range order {
		if cols[f] {
			sort = append(sort, `"`+f+`"`)
		}
	}
	if len(sort) > 0 {
		query += " ORDER BY " + strings.Join(sort, ",")
	}
	rows, e := s.db.QueryContext(s.ctx, query+" LIMIT 100001", args...)
	if e != nil {
		return nil, fs.ErrInvalid
	}
	defer rows.Close()
	var result []Object
	size := 0
	for rows.Next() {
		values := make([]any, len(names))
		ptrs := make([]any, len(names))
		for k := range values {
			ptrs[k] = &values[k]
		}
		if rows.Scan(ptrs...) != nil {
			return nil, fs.ErrInvalid
		}
		row := Object{}
		for k, name := range names {
			switch x := values[k].(type) {
			case string:
				size += len(x)
			case []byte:
				size += len(x)
				if table != "attachments" {
					values[k] = string(x)
				}
			}
			if size > MaxSourceFile {
				return nil, fs.ErrInvalid
			}
			row[name] = values[k]
		}
		result = append(result, row)
		if len(result) > 100000 {
			return nil, fs.ErrInvalid
		}
	}
	if rows.Err() != nil {
		return nil, fs.ErrInvalid
	}
	return result, nil
}
func (i *Index) sqlite(ctx context.Context, root *os.Root, name string) error {
	tmp, e := os.MkdirTemp("", "bq-history-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(tmp)
	dst := filepath.Join(tmp, "history.db")
	if e = copyDatabase(ctx, root, name, dst); e != nil {
		return e
	}
	path := filepath.ToSlash(dst)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_query_only=on&_busy_timeout=1000"}
	db, e := sql.Open("sqlite3", uri.String())
	if e != nil {
		return fs.ErrInvalid
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, e = db.ExecContext(ctx, "PRAGMA trusted_schema=OFF"); e != nil {
		return fs.ErrInvalid
	}
	s := snapshot{ctx, db, map[string]map[string]bool{}}
	tables := map[string][]string{"ollama": {"chats"}, "opencode": {"session", "session_v2"}, "bqtrain": {"chat_threads"}, "hermes": {"sessions"}}[i.Source.Key]
	var groups = map[string]Object{}
	if i.Source.Key == "bqtrain" {
		if !s.columns("bq_train_runs")["id"] || !s.columns("bq_project_roots")["project_id"] {
			return fs.ErrInvalid
		}
		projects, _ := s.selectRows("chat_projects", "id name instructions", "", nil)
		for _, p := range projects {
			groups[serial(p["id"])] = p
		}
	}
	found := false
	for _, table := range tables {
		if !s.columns(table)["id"] {
			continue
		}
		found = true
		records, e := s.selectRows(
			table,
			"id name title created updated created_at updated_at started_at ended_at last_activity_at time_created time_updated project_id parent_id archived hidden model_id cwd directory",
			"",
			nil,
			"id",
		)
		if e != nil {
			return e
		}
		for _, row := range records {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if row["hidden"] == int64(1) || i.Source.Key == "opencode" && serial(row["parent_id"]) != "" {
				continue
			}
			id := serial(row["id"])
			if id == "" {
				continue
			}
			b := newTranscript(ID(i.Source.Key, filepath.ToSlash(name), id))
			b.t.Title = text(row, "title", "name")
			b.t.Archived = row["archived"] == int64(1)
			b.t.Model = text(row, "model_id")
			b.t.Updated = timestamp(
				first(
					row,
					"last_activity_at",
					"updated_at",
					"time_updated",
					"updated",
					"ended_at",
					"created_at",
					"started_at",
				),
			)
			group, label, instructions := text(row, "cwd", "directory"), "", ""
			switch i.Source.Key {
			case "opencode":
				e = s.openCode(&b, table == "session_v2", row["id"])
			case "bqtrain":
				group = serial(row["project_id"])
				if p := groups[group]; p != nil {
					label, instructions = text(p, "name"), text(p, "instructions")
				}
				e = s.flat(&b, "chat_messages", "thread_id", row["id"])
			case "ollama":
				e = s.flat(&b, "messages", "chat_id", row["id"])
			case "hermes":
				if group == "" && filepath.Dir(name) != "." {
					group = filepath.Base(filepath.Dir(name))
				}
				e = s.flat(&b, "messages", "session_id", row["id"])
			}
			if e != nil {
				i.warn(name)
				continue
			}
			if e = i.add(b.t, group, label, instructions); e != nil {
				return e
			}
		}
	}
	if !found {
		return fs.ErrInvalid
	}
	return nil
}
func serial(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
func (s *snapshot) flat(b *transcript, table, key string, id any) error {
	msgs, e := s.selectRows(
		table,
		"id role content content_json attachments_json created_at timestamp created message_uid tool_calls tool_call_id parent_id result",
		key,
		id,
		"created_at",
		"timestamp",
		"created",
		"id",
	)
	if e != nil {
		return e
	}
	hasImages, hasTools := false, false
	if key == "chat_id" {
		hasImages = s.columns("attachments")["message_id"]
		hasTools = s.columns("tool_calls")["message_id"]
	}
	for _, m := range msgs {
		rawID := m["id"]
		m["id"] = serial(rawID)
		m["parent_id"] = serial(m["parent_id"])
		if m["content_json"] != nil {
			m["content"] = decoded(m["content_json"])
		} else if v := decoded(m["content"]); list(v) != nil {
			m["content"] = v
		}
		m["attachments"] = decoded(m["attachments_json"])
		m["tool_calls"] = decoded(m["tool_calls"])
		if hasImages {
			attachments, _ := s.selectRows("attachments", "id data type", "message_id", rawID, "id")
			var images []any
			for _, a := range attachments {
				if blob, ok := a["data"].([]byte); ok && len(blob) < 12<<20 {
					images = append(images, base64.StdEncoding.EncodeToString(blob))
				} else if v := text(a, "data"); v != "" {
					images = append(images, v)
				}
			}
			m["images"] = images
		}
		if hasTools {
			calls, _ := s.selectRows(
				"tool_calls",
				"id function_name function_arguments function_result result",
				"message_id",
				rawID,
				"id",
			)
			var parts []any
			for _, call := range calls {
				call["id"] = serial(call["id"])
				call["result"] = first(call, "function_result", "result")
				parts = append(parts, call)
			}
			m["tool_calls"] = parts
		}
		b.message(m, 0)
	}
	return nil
}

func (s *snapshot) openCode(b *transcript, v2 bool, id any) error {
	table, parts := "message", "part"
	if v2 {
		table, parts = "session_message", "session_part"
	}
	messages, e := s.selectRows(
		table,
		"id role type data time_created seq ordinal",
		"session_id",
		id,
		"seq",
		"ordinal",
		"time_created",
		"id",
	)
	if e != nil {
		return e
	}
	byID := map[string][]any{}
	if s.columns(parts)["session_id"] {
		items, err := s.selectRows(
			parts,
			"id message_id type data time_created ordinal seq",
			"session_id",
			id,
			"ordinal",
			"seq",
			"time_created",
			"id",
		)
		if err != nil {
			return err
		}
		for _, part := range items {
			key := serial(part["message_id"])
			byID[key] = append(byID[key], openCodePart(part))
		}
	}
	for _, msg := range messages {
		data := obj(decoded(msg["data"]))
		if data == nil {
			data = Object{}
		}
		if data["summary"] == true {
			continue
		}
		role := text(data, "role", "type")
		if role == "" {
			role = text(msg, "role", "type")
		}
		key := serial(msg["id"])
		blocks := byID[key]
		if !s.columns(parts)["session_id"] {
			items, err := s.selectRows(
				parts,
				"id message_id type data time_created ordinal seq",
				"message_id",
				msg["id"],
				"ordinal",
				"seq",
				"time_created",
				"id",
			)
			if err != nil {
				return err
			}
			for _, part := range items {
				blocks = append(blocks, openCodePart(part))
			}
		}
		if len(blocks) == 0 {
			blocks = list(data["parts"])
		}
		data["role"], data["id"] = role, key
		if len(blocks) > 0 {
			data["content"] = blocks
		}
		b.message(data, timestamp(msg["time_created"]))
	}
	return nil
}
func openCodePart(part Object) any {
	v := decoded(part["data"])
	if fields := obj(v); fields != nil {
		if fields["type"] == nil {
			fields["type"] = part["type"]
		}
		if fields["type"] == "shell" {
			fields["type"] = "tool"
			fields["name"] = "terminal"
			fields["input"] = Object{"command": fields["command"]}
		}
		return fields
	}
	return v
}
