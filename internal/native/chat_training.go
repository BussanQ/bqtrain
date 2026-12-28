package native

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
)

type corpusMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}
type corpusRow struct {
	Messages []corpusMessage `json:"messages"`
}

var privateThought = regexp.MustCompile(`(?is)<think>.*?(?:</think>|$)`)

// Training examples deliberately omit hidden prompts, tool calls and tool
// results, reasoning parts, attachment contents and filenames. An explicit
// leading system message can be included separately by the user.
func trainingText(content string, assistant bool) string {
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	var text string
	if json.Unmarshal([]byte(content), &parts) == nil {
		chunks := []string{}
		for _, p := range parts {
			if p.Type == "text" && p.Text != "" {
				chunks = append(chunks, p.Text)
			}
		}
		text = strings.Join(chunks, "\n")
	} else if json.Unmarshal([]byte(content), &text) != nil {
		return ""
	}
	if assistant {
		text = privateThought.ReplaceAllString(text, "")
	}
	return strings.TrimSpace(text)
}

func readTrainingBranch(ctx context.Context, tx *sql.Tx, id string) ([]M, error) {
	var tip string
	e := tx.QueryRowContext(ctx, "SELECT tip FROM bq_chat_views WHERE thread=?", id).Scan(&tip)
	if e != nil && e != sql.ErrNoRows {
		return nil, e
	}
	// Read only the data necessary to select the visible branch. Avoid
	// decoding attachment columns or materializing entire chat backups.
	cursor, e := tx.QueryContext(ctx, `SELECT id,coalesce(parent_id,''),role,content_json,
  coalesce(json_extract(metadata_json,'$.generationStatus'),''),
  coalesce(json_extract(metadata_json,'$.generationSettled'),1)=0
  OR coalesce(json_extract(metadata_json,'$.bqNativePending'),0)=1
  OR coalesce(json_extract(metadata_json,'$.bq.error'),'')!=''
  OR coalesce(json_extract(metadata_json,'$.error'),'')!=''
  FROM chat_messages WHERE thread_id=? ORDER BY created_at,rowid`, id)
	if e != nil {
		return nil, e
	}
	defer cursor.Close()
	var all []M
	total := 0
	for cursor.Next() {
		var mid, parent, role, content, status string
		var bad bool
		if e = cursor.Scan(&mid, &parent, &role, &content, &status, &bad); e != nil {
			return nil, e
		}
		text := ""
		if !bad && (status == "" || status == "completed") {
			text = trainingText(content, role == "assistant")
		}
		total += len(text)
		if total > datasetMaxRecord || len(all) > 100000 {
			return nil, errors.New("一条对话过大，请缩小导出范围")
		}
		all = append(all, M{"id": mid, "parentId": parent, "role": role, "text": text})
	}
	if e = cursor.Err(); e != nil || len(all) == 0 {
		return nil, e
	}
	if tip == "" {
		tip = str(all[len(all)-1], "id")
	}
	return chatBranch(all, tip)
}

func completedPairs(branch []M, system bool) []corpusMessage {
	var out []corpusMessage
	pending := ""
	for i, part := range branch {
		text := str(part, "text")
		switch part["role"] {
		case "system":
			if i == 0 && system && text != "" {
				out = append(out, corpusMessage{"system", text})
			}
		case "user":
			pending = text
		case "assistant":
			if pending != "" && text != "" {
				out = append(out, corpusMessage{"user", pending}, corpusMessage{"assistant", text})
			}
			pending = ""
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

type trainingCorpus struct {
	count, turns, skipped, duplicates int
	size                              int64
	examples                          []corpusRow
	seen                              map[[32]byte]bool
}

func (c *trainingCorpus) write(w io.Writer, items []corpusMessage, limit int64) error {
	b, e := json.Marshal(corpusRow{Messages: items})
	if e != nil {
		return e
	}
	if len(b) >= datasetMaxRecord {
		return errors.New("单条训练样本超过 32 MiB，请按轮次拆分")
	}
	key := sha256.Sum256(b)
	if c.seen[key] {
		c.duplicates++
		return nil
	}
	if len(c.seen) >= 500000 {
		return errors.New("训练样本超过 50 万条，请分批导出")
	}
	c.seen[key] = true
	b = append(b, '\n')
	c.size += int64(len(b))
	if c.size > limit {
		return datasetTooLarge
	}
	if _, e = w.Write(b); e != nil {
		return e
	}
	c.count++
	c.turns += len(items) / 2
	if len(c.examples) < 3 {
		sample := make([]corpusMessage, 0, min(len(items), 9))
		for _, p := range items[:min(len(items), 9)] {
			sample = append(sample, corpusMessage{p.Role, excerpt(p.Content, 480)})
		}
		c.examples = append(c.examples, corpusRow{Messages: sample})
	}
	return nil
}

func (s *Service) chatTraining(w http.ResponseWriter, r *http.Request, m M, tx *sql.Tx, chats []M) (any, error) {
	ctx := r.Context()
	if !s.owner() || r.Method != "POST" || r.URL.Query().Get("scope") != "selected" {
		return nil, noAccess
	}
	if len(chats) != len(list(m["ids"])) {
		return nil, errors.New("所选对话已经变化，请刷新后重新选择")
	}
	action := str(m, "action")
	if action != "preview" && action != "store" && action != "download" {
		return nil, noAccess
	}
	if action == "store" && ctx.Value(limitedRemoteKey{}) == true {
		fail(w, http.StatusForbidden, noAccess)
		return nil, sent
	}
	if action != "preview" && (str(m, "digest") == "" || m["confirmed"] != true) {
		return nil, errors.New("请先预览并确认训练数据")
	}
	var target *os.File
	var dir *os.Root
	var err error
	tmp := randomID() + ".part"
	if action == "store" {
		dir, err = s.datasetDir("uploads", true)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		target, err = dir.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		defer dir.Remove(tmp)
	} else if action == "download" {
		target, err = os.CreateTemp("", ".bq-chat-training-*")
		if err != nil {
			return nil, err
		}
		defer os.Remove(target.Name())
	}
	sum := sha256.New()
	var writer io.Writer = sum
	if target != nil {
		defer target.Close()
		writer = io.MultiWriter(sum, target)
	}
	c := trainingCorpus{seen: map[[32]byte]bool{}, examples: []corpusRow{}}
	limit := int64(500 << 20)
	var raw string
	if e := tx.QueryRowContext(ctx, "SELECT value_json FROM app_settings WHERE key='max_upload_size_mb'").Scan(&raw); e == nil {
		var mb int64
		if json.Unmarshal([]byte(raw), &mb) == nil && mb > 0 {
			limit = min(limit, mb<<20)
		}
	}
	for _, t := range chats {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		branch, e := readTrainingBranch(ctx, tx, str(t, "id"))
		if e != nil {
			return nil, e
		}
		items := completedPairs(branch, m["include_system"] == true)
		if len(items) == 0 {
			c.skipped++
			continue
		}
		if m["split_turns"] == true {
			first := len(items) % 2
			for i := first; i < len(items); i += 2 {
				row := append(items[:first:first], items[i:i+2]...)
				if e = c.write(writer, row, limit); e != nil {
					return nil, e
				}
			}
		} else if e = c.write(writer, items, limit); e != nil {
			return nil, e
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sum.Sum(nil))
	info := M{
		"digest":     digest,
		"rows":       c.count,
		"turns":      c.turns,
		"bytes":      c.size,
		"skipped":    c.skipped,
		"duplicates": c.duplicates,
		"examples":   c.examples,
	}
	if action == "preview" {
		return info, nil
	}
	if c.count == 0 || str(m, "digest") != digest {
		return nil, errors.New("训练内容已经变化或没有可用样本，请重新预览")
	}
	if !s.owner() || ctx.Err() != nil {
		return nil, noAccess
	}
	if action == "download" {
		if _, err = target.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Content-Disposition", `attachment; filename="bqtrain-chats.jsonl"`)
		w.Header().Set("Cache-Control", "no-store")
		if _, err = io.Copy(w, target); err != nil {
			s.log("对话训练数据导出中断")
		}
		return nil, sent
	}
	if err = target.Sync(); err != nil {
		return nil, err
	}
	if err = target.Close(); err != nil {
		return nil, err
	}
	name := "chats-" + digest[:12] + ".jsonl"
	return s.publishDataset(
		ctx,
		dir,
		tmp,
		name,
		name,
		c.size,
		&datasetRows{total: int64(c.count), columns: []string{"messages"}},
	)
}
