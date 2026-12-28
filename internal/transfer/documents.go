package transfer

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Documents are parsed in memory. ZIP entries are never written to disk and
// the same total limit applies to an archive and an uncompressed upload.
type Document struct {
	Name    string          `json:"name"`
	Format  string          `json:"format"`
	Data    json.RawMessage `json:"data"`
	Skipped int             `json:"skipped,omitempty"`
}
type Documents struct {
	Files   []Document `json:"files"`
	Failed  []string   `json:"failed"`
	Skipped int        `json:"skipped"`
}

const MaxEntries = 4096

var errFileTooLarge = errors.New("单次读取的文件或 ZIP 解压后不能超过 64 MiB")

func Decode(ctx context.Context, name string, input []byte) (Documents, error) {
	docs := Documents{Files: []Document{}, Failed: []string{}}
	if len(input) > MaxSourceFile {
		return docs, errFileTooLarge
	}
	parsed := 0
	failed := func(file string) {
		docs.Skipped++
		if len(docs.Failed) < 20 {
			docs.Failed = append(docs.Failed, Short(path.Base(file), 128))
		}
	}
	add := func(file string, data []byte) error {
		doc, e := decodeDocument(ctx, file, data)
		if e != nil {
			failed(file)
			return ctx.Err()
		}
		parsed += len(doc.Data)
		if parsed > MaxSourceFile*2 {
			return errFileTooLarge
		}
		docs.Files = append(docs.Files, doc)
		return ctx.Err()
	}
	if !strings.EqualFold(path.Ext(name), ".zip") {
		return docs, add(name, input)
	}
	archive, e := zip.NewReader(bytes.NewReader(input), int64(len(input)))
	if e != nil || len(archive.File) > MaxEntries {
		return docs, errors.New("ZIP 文件无效或条目超过 4096 个")
	}
	budget := int64(MaxSourceFile)
	for _, f := range archive.File {
		if e = ctx.Err(); e != nil {
			return docs, e
		}
		if f.FileInfo().IsDir() || strings.HasPrefix(f.Name, "__MACOSX/") || strings.HasPrefix(path.Base(f.Name), ".") {
			continue
		}
		switch strings.ToLower(path.Ext(f.Name)) {
		case ".json", ".jsonl", ".ndjson", ".md", ".markdown", ".csv":
		default:
			continue
		}
		if !fs.ValidPath(f.Name) || strings.ContainsAny(f.Name, "\\:\x00") || !f.Mode().IsRegular() || f.Flags&1 != 0 ||
			!utf8.ValidString(f.Name) {
			failed(f.Name)
			continue
		}
		if f.UncompressedSize64 > uint64(budget) {
			return docs, errFileTooLarge
		}
		reader, e := f.Open()
		if e != nil {
			failed(f.Name)
			continue
		}
		data, e := io.ReadAll(io.LimitReader(reader, budget+1))
		reader.Close()
		budget -= int64(len(data))
		if budget < 0 {
			return docs, errFileTooLarge
		}
		if e != nil || uint64(len(data)) != f.UncompressedSize64 {
			failed(f.Name)
			continue
		}
		if e = add(f.Name, data); e != nil {
			return docs, e
		}
	}
	return docs, nil
}
func decodeDocument(ctx context.Context, name string, data []byte) (Document, error) {
	doc := Document{Name: Short(path.Base(name), 192), Format: "JSON"}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if !utf8.Valid(data) || len(data) == 0 {
		return doc, fs.ErrInvalid
	}
	var result any
	switch strings.ToLower(path.Ext(name)) {
	case ".csv":
		doc.Format = "CSV"
		rows, skipped, err := csvDocument(ctx, data)
		if err != nil {
			return doc, err
		}
		doc.Skipped = skipped
		result = rows
	case ".md", ".markdown":
		doc.Format = "Markdown"
		row := markdownDocument(data)
		if row == nil {
			return doc, fs.ErrInvalid
		}
		result = row
	case ".json", ".jsonl", ".ndjson":
		if json.Valid(data) {
			doc.Data = data
			return doc, nil
		}
		doc.Format = "JSONL"
		var rows []json.RawMessage
		for line := range bytes.Lines(data) {
			if ctx.Err() != nil {
				return doc, ctx.Err()
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			if !json.Valid(line) || line[0] != '{' {
				doc.Skipped++
				continue
			}
			rows = append(rows, line)
			if len(rows) > 100000 {
				return doc, fs.ErrInvalid
			}
		}
		if len(rows) == 0 {
			return doc, fs.ErrInvalid
		}
		result = rows
	default:
		return doc, fs.ErrInvalid
	}
	var e error
	doc.Data, e = json.Marshal(result)
	return doc, e
}

func csvDocument(ctx context.Context, data []byte) ([]Object, int, error) {
	parser := csv.NewReader(bytes.NewReader(data))
	parser.TrimLeadingSpace = true
	columns, err := parser.Read()
	if err != nil || len(columns) > 512 {
		return nil, 0, fs.ErrInvalid
	}
	for i, col := range columns {
		columns[i] = strings.ToLower(strings.TrimSpace(col))
	}
	threads := []Object{}
	groups := map[string]int{}
	rejected := 0
	for n := 0; ; n++ {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		values, err := parser.Read()
		if err == io.EOF {
			break
		}
		if n >= 100000 {
			return nil, 0, fs.ErrInvalid
		}
		if err != nil {
			rejected++
			continue
		}
		row := Object{}
		for i, value := range values {
			row[columns[i]] = value
		}
		id := text(row, "thread_id", "conversation_id", "chat_id", "session_id", "threadid")
		title := text(row, "title", "name", "conversation_title")
		var messages []Object
		if raw := text(row, "messages"); raw != "" {
			if json.Unmarshal([]byte(raw), &messages) != nil || len(messages) == 0 {
				rejected++
				continue
			}
			if id == "" {
				id = strconv.Itoa(n)
			}
		} else if role := text(row, "role", "sender", "from", "author"); role != "" {
			content := text(row, "content", "text", "message", "value")
			if content == "" {
				rejected++
				continue
			}
			message := Object{"role": role, "content": content}
			if stamp := text(row, "timestamp", "created_at", "createdat", "time"); stamp != "" {
				if num, e := strconv.ParseFloat(stamp, 64); e == nil {
					message["createdAt"] = timestamp(num)
				} else {
					message["createdAt"] = stamp
				}
			}
			messages = []Object{message}
		} else {
			a, b := text(row, "prompt", "instruction", "input", "question", "user"), text(row, "completion", "response", "output", "answer", "assistant")
			if a == "" || b == "" {
				rejected++
				continue
			}
			if id == "" {
				id = strconv.Itoa(n)
			}
			messages = []Object{{"role": "user", "content": a}, {"role": "assistant", "content": b}}
		}
		pos, ok := groups[id]
		if !ok {
			pos = len(threads)
			groups[id] = pos
			threads = append(threads, Object{"title": title, "messages": []Object{}})
		}
		thread := threads[pos]
		thread["messages"] = append(thread["messages"].([]Object), messages...)
	}
	if len(threads) == 0 {
		return nil, rejected, fs.ErrInvalid
	}
	return threads, rejected, nil
}

var markdownRole = regexp.MustCompile(
	`(?i)^(?:#{1,6}\s+|\*\*)?(?:👤|🤖)?\s*(user|human|you|assistant|chatgpt|claude|gemini|gpt|bot|model|system|用户|提问|我|助手|回答|模型|系统)(?:\*\*)?\s*(?:[：:]\s*(?:\*\*)?\s*(.*))?$`,
)

func markdownDocument(data []byte) Object {
	title, role, fence := "", "", ""
	messages := []Object{}
	var content strings.Builder
	flush := func() {
		if body := strings.TrimSpace(content.String()); role != "" && body != "" {
			messages = append(messages, Object{"role": role, "content": body})
		}
		content.Reset()
	}
	for line := range strings.Lines(string(data)) {
		clean := strings.TrimSpace(line)
		if fence != "" {
			content.WriteString(line)
			if strings.HasPrefix(clean, fence) {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(clean, "```") || strings.HasPrefix(clean, "~~~") {
			fence = clean[:3]
		}
		if m := markdownRole.FindStringSubmatch(clean); m != nil &&
			(strings.HasPrefix(clean, "#") || strings.HasPrefix(clean, "**") || strings.ContainsAny(clean, "：:")) {
			flush()
			switch strings.ToLower(m[1]) {
			case "user", "human", "you", "用户", "提问", "我":
				role = "user"
			case "system", "系统":
				role = "system"
			default:
				role = "assistant"
			}
			if m[2] != "" {
				content.WriteString(m[2] + "\n")
			}
		} else if role == "" && strings.HasPrefix(clean, "# ") {
			title = strings.TrimSpace(clean[2:])
		} else if role != "" {
			content.WriteString(line)
		}
	}
	flush()
	if len(messages) == 0 {
		return nil
	}
	return Object{"title": title, "messages": messages}
}
