package native

import (
	"archive/zip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bqtrain/internal/transfer"
)

func (s *Service) chatDocuments(w http.ResponseWriter, r *http.Request) (any, error) {
	limit := int64(transfer.MaxSourceFile)
	if mb, ok := s.get("max_upload_size_mb", nil).(float64); ok && mb >= 1 && mb < 64 {
		limit = int64(mb) << 20
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit+65536)
	reader, e := r.MultipartReader()
	if e != nil {
		return nil, errors.New("请选择对话文件")
	}
	part, e := reader.NextPart()
	if e != nil || part.FormName() != "file" || part.FileName() == "" {
		return nil, errors.New("无法读取对话文件")
	}
	defer part.Close()
	data, e := io.ReadAll(io.LimitReader(part, limit+1))
	if e != nil || int64(len(data)) > limit {
		return nil, fmt.Errorf("读取已中断或文件超过 %d MiB", limit>>20)
	}
	return transfer.Decode(r.Context(), part.FileName(), data)
}

// Project exports intentionally omit API keys, working directories, tokens,
// tool approvals and binary originals. The embedded messages include all
// branches and any inline attachments already stored with those messages.
func (s *Service) chatArchive(w http.ResponseWriter, r *http.Request, m M) (any, error) {
	q := r.URL.Query()
	id := q.Get("id")
	if id == "" && (q.Get("scope") == "thread" || q.Get("scope") == "project") {
		return nil, errors.New("请选择导出范围")
	}
	format := q.Get("format")
	switch format {
	case "", "json", "zip", "markdown", "markdown-zip", "jsonl", "training":
	default:
		return nil, errors.New("无效的导出格式")
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	clause := " WHERE 1"
	args := []any{}
	switch q.Get("scope") {
	case "", "all":
	case "selected":
		ids := list(m["ids"])
		if len(ids) == 0 || len(ids) > transfer.MaxSessions {
			return nil, errors.New("请选择 1 到 20000 条对话")
		}
		for _, raw := range ids {
			if id, ok := raw.(string); !ok || id == "" || len(id) > 4096 {
				return nil, errors.New("无效的会话标识")
			}
		}
		clause += " AND id IN (SELECT value FROM json_each(?))"
		args = append(args, encode(ids))
	case "projects":
		clause += " AND project_id IS NOT NULL"
	case "project":
		clause += " AND project_id=?"
		args = append(args, id)
	case "thread":
		clause += " AND (id=? OR pair_id=(SELECT pair_id FROM chat_threads WHERE id=?))"
		args = append(args, id, id)
	default:
		return nil, pass
	}
	switch q.Get("archived") {
	case "all":
	case "true":
		clause += " AND archived=1"
	default:
		clause += " AND archived=0"
	}
	days := map[string]int{"week": 7, "month": 30, "year": 365}[q.Get("range")]
	if days > 0 {
		clause += " AND coalesce(updated_at,created_at)>=?"
		args = append(args, time.Now().AddDate(0, 0, -days).UnixMilli())
	} else if value := q.Get("range"); value != "" && value != "all" {
		return nil, errors.New("无效的导出时间范围")
	}
	chats, e := rows(tx, threads+clause+" ORDER BY updated_at DESC,id", args...)
	if e != nil {
		return nil, e
	}
	if format == "training" {
		return s.chatTraining(w, r, m, tx, chats)
	}
	projects, e := rows(tx, `SELECT p.id,p.name,coalesce(p.instructions,'') instructions,p.memory_mode memoryMode,
 p.created_at createdAt,p.updated_at updatedAt,g.group_id folderId,coalesce(g.pinned,0) pinned
 FROM chat_projects p LEFT JOIN bq_project_placement g ON g.project=p.id`)
	if e != nil {
		return nil, e
	}
	omitProjects := q.Get("projects") == "false"
	filter := omitProjects || days > 0 || q.Get("scope") == "selected" || q.Get("scope") == "project" ||
		q.Get("scope") == "thread"
	matched := map[string]bool{}
	if q.Get("scope") == "project" {
		matched[id] = true
	}
	for _, t := range chats {
		if omitProjects {
			t["projectId"] = nil
		}
		matched[str(t, "projectId")] = true
		delete(obj(t["settings"]), "computerSession")
	}
	projectInfo := map[string]M{}
	exported := []M{}
	for _, p := range projects {
		if !omitProjects && (!filter || matched[str(p, "id")]) {
			exported = append(exported, p)
			projectInfo[str(p, "id")] = p
		}
	}
	if format == "" || format == "json" {
		ms, e := rows(tx, messageRows+" WHERE thread_id IN (SELECT id FROM chat_threads"+clause+")"+ordered, args...)
		if e != nil {
			return nil, e
		}
		result := M{"threads": chats, "messages": ms, "projects": exported}
		if !filter {
			groups, e := listGroups(tx)
			if e != nil {
				return nil, e
			}
			result["folders"] = groups
		}
		return result, nil
	}
	if len(chats) == 0 {
		return nil, errors.New("没有符合条件的对话")
	}
	if format == "markdown" || format == "jsonl" {
		if format == "markdown" {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		} else {
			w.Header().Set("Content-Type", "application/x-ndjson")
		}
		for _, t := range chats {
			if r.Context().Err() != nil {
				break
			}
			ms, e := rows(tx, messages+ordered, t["id"])
			if e == nil {
				if format == "markdown" {
					e = archiveMarkdown(w, t, ms)
				} else {
					e = json.NewEncoder(w).Encode(M{"title": t["title"], "messages": ms})
				}
			}
			if e != nil {
				s.log("对话导出中断")
				break
			}
		}
		return nil, sent
	}
	w.Header().Set("Content-Type", "application/zip")
	archive := zip.NewWriter(w)
	for i, t := range chats {
		ms, err := rows(tx, messages+ordered, t["id"])
		if err != nil {
			e = err
			break
		}
		selected := []M{}
		if p := projectInfo[str(t, "projectId")]; p != nil {
			selected = append(selected, p)
		}
		ext := ".json"
		if format == "markdown-zip" {
			ext = ".md"
		}
		target, err := archive.Create(fmt.Sprintf("%04d-%s%s", i+1, archiveTitle(str(t, "title")), ext))
		if err != nil {
			e = err
			break
		}
		if format == "markdown-zip" {
			e = archiveMarkdown(target, t, ms)
		} else {
			e = json.NewEncoder(target).Encode(M{"threads": []M{t}, "messages": ms, "projects": selected})
		}
		if e != nil {
			break
		}
	}
	if err := archive.Close(); e != nil || err != nil {
		s.log("对话归档中断")
	}
	return nil, sent
}

func archiveTitle(title string) string {
	clean := strings.Map(func(r rune) rune {
		if !strconv.IsPrint(r) || strings.ContainsRune("/\\:*?\"<>|", r) {
			return '-'
		}
		return r
	}, title)
	runes := []rune(strings.Trim(clean, " ."))
	if len(runes) == 0 {
		return "chat"
	}
	return string(runes[:min(len(runes), 64)])
}

func archiveMarkdown(w io.Writer, t M, ms []M) error {
	if _, e := fmt.Fprintf(w, "# %s\n\n", strings.Join(strings.Fields(str(t, "title")), " ")); e != nil {
		return e
	}
	for _, m := range ms {
		role := map[string]string{"assistant": "助手", "user": "用户", "system": "系统"}[str(m, "role")]
		if role == "" {
			continue
		}
		if _, e := fmt.Fprintf(w, "## %s\n\n", role); e != nil {
			return e
		}
		for _, v := range list(m["content"]) {
			p := obj(v)
			var body string
			switch p["type"] {
			case "text", "reasoning", "thinking":
				body = str(p, "text")
			case "image":
				body = "[图片]"
			case "tool-call":
				body = "[工具记录] " + str(p, "toolName") + "\n\n" + encode(p["result"])
			case "source":
				body = str(p, "url")
			}
			if body != "" {
				if _, e := fmt.Fprint(w, body, "\n\n"); e != nil {
					return e
				}
			}
		}
	}
	return nil
}
