package native

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
)

func (s *Service) chatDirectory(w http.ResponseWriter, r *http.Request, id, action string, m M) (any, error) {
	if !s.owner() || s.member != nil || r.Context().Value(limitedRemoteKey{}) == true || !workspaceBaseName(id) ||
		!scopeExists(s.db, "threads/"+id) {
		return nil, noAccess
	}
	if r.Method == "GET" && action == "edits" {
		return s.chatEdits(r, id)
	}
	key, ok := strings.CutPrefix(action, "workdir/")
	if !ok {
		return nil, pass
	}
	lock := &s.workspace.scratch[sha256.Sum256([]byte(id))[0]%32]
	if !lock.TryLock() {
		return nil, errors.New("文件仍在使用，请稍后重试")
	}
	defer lock.Unlock()
	if !scopeExists(s.db, "threads/"+id) {
		return nil, noAccess
	}
	root, e := s.openDataFolder(join(workspaceDir, "sandbox", id), true)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if key == "tree" {
		key = ""
	} else {
		key = "/" + key
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		var active bool
		e = s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id=? AND json_extract(metadata_json,'$.generationSettled')=0)`, id).
			Scan(&active)
		if e != nil || active {
			return nil, errors.New("请等待回复完成后修改文件")
		}
	}
	output, e := workspaceFiles(w, r, M{}, root, "files"+key, m)
	if data, ok := output.(M); ok {
		delete(data, "root")
	}
	return output, e
}

func (s *Service) chatEdits(r *http.Request, thread string) (M, error) {
	q := r.URL.Query()
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	changes, e := rows(
		tx,
		"SELECT message,path,previous,current,seq FROM bq_scratch_changes WHERE thread=? ORDER BY seq DESC LIMIT 50001",
		thread,
	)
	if e != nil {
		return nil, e
	}
	if len(changes) > 50000 {
		return nil, errors.New("变更记录过多，请另建对话")
	}
	last := ""
	byPath := map[string]M{}
	for _, change := range changes {
		if last == "" {
			last = str(change, "message")
		}
		if q.Get("scope") == "latest" && change["message"] != last {
			continue
		}
		name := str(change, "path")
		item := byPath[name]
		if item == nil {
			item = M{"path": name, "message": change["message"], "current": change["current"], "seq": change["seq"]}
			byPath[name] = item
		} else if item["previous"] != change["current"] {
			item["interrupted"] = true
		}
		item["previous"] = change["previous"]
		if change["current"] == untracked || change["previous"] == untracked {
			item["untracked"] = true
		}
	}
	if name := q.Get("path"); name != "" {
		change, exists := byPath[name]
		if !exists {
			return nil, projectConflict
		}
		if change["untracked"] == true {
			return M{"untracked": true}, nil
		}
		values := []string{}
		cut := false
		for _, key := range []string{"previous", "current"} {
			digest := str(change, key)
			raw := []byte{}
			if digest != "" {
				if e = tx.QueryRow("SELECT data FROM bq_scratch_data WHERE thread=? AND digest=?", thread, digest).Scan(&raw); e != nil ||
					scratchDigest(raw) != digest {
					return nil, errors.New("快照缺失，请查看文件")
				}
			}
			if !utf8.Valid(raw) || strings.IndexByte(string(raw), 0) >= 0 {
				return M{"binary": true}, nil
			}
			limited := string(raw[:min(192<<10, len(raw))])
			if len(limited) != len(raw) {
				cut = true
				limited = strings.ToValidUTF8(limited, "")
			}
			lines := strings.SplitAfter(limited, "\n")
			if len(lines) > 2000 {
				cut = true
				lines = lines[:2000]
			}
			if q.Get("ignore_space") == "true" {
				for i, line := range lines {
					lines[i] = strings.Join(strings.Fields(line), "") + "\n"
				}
			}
			values = append(values, strings.Join(lines, ""))
		}
		diff, e := difflib.GetUnifiedDiffString(
			difflib.UnifiedDiff{
				A:        difflib.SplitLines(values[0]),
				B:        difflib.SplitLines(values[1]),
				FromFile: "before/" + name,
				ToFile:   "after/" + name,
				Context:  3,
			},
		)
		if e != nil {
			return nil, e
		}
		return M{
			"diff":        diff,
			"truncated":   cut,
			"message":     change["message"],
			"interrupted": change["interrupted"] == true,
		}, nil
	}
	files := []M{}
	for _, item := range byPath {
		kind := "modified"
		switch {
		case item["untracked"] == true:
			kind = "untracked"
		case item["previous"] == item["current"]:
			kind = "unchanged"
		case item["previous"] == "":
			kind = "added"
		case item["current"] == "":
			kind = "deleted"
		}
		item["kind"] = kind
		delete(item, "previous")
		delete(item, "current")
		files = append(files, item)
	}
	slices.SortFunc(files, func(a, b M) int { return strings.Compare(str(a, "path"), str(b, "path")) })
	return M{"files": files, "latest": last}, nil
}
