package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"bqtrain/internal/transfer"
)

type historyBatch struct {
	service *Service
	tx      *sql.Tx
	scope   string
	req     *historyRequest
	report  M
	cleanup []func()
	groups  map[string]transfer.Project
}

func (b *historyBatch) count(k string) {
	b.report[k] = num(b.report, k) + 1
}
func (b *historyBatch) link(kind, original, target, revision string) error {
	_, e := b.tx.Exec(`INSERT INTO bq_import_map(scope,kind,original,target,revision) VALUES(?,?,?,?,?)
 ON CONFLICT(scope,kind,original) DO UPDATE SET target=excluded.target,revision=excluded.revision`, b.scope, kind, original, target, revision)
	return e
}
func (b *historyBatch) project(group string) (any, bool, error) {
	p, ok := b.groups[group]
	if !b.req.CreateProjects || !ok {
		return nil, true, nil
	}
	var id string
	var exists bool
	e := b.tx.QueryRow(`SELECT a.target,p.id IS NOT NULL FROM bq_import_map a LEFT JOIN chat_projects p ON a.target=p.id WHERE a.scope=? AND a.kind='project' AND a.original=?`, b.scope, group).
		Scan(&id, &exists)
	if e == nil {
		if exists {
			return id, true, nil
		}
		if !b.req.Restore {
			return nil, false, nil
		}
	} else if !errors.Is(e, sql.ErrNoRows) {
		return nil, false, e
	}
	root, identity, rollback, e := b.service.newProjectRoot()
	if e != nil {
		return nil, false, e
	}
	b.cleanup = append(b.cleanup, rollback)
	id = randomID()[:32]
	instructions := ""
	if b.req.ProjectInstructions {
		instructions = p.Instructions
	}
	// The original folder is only a grouping label. No path, skills, tools or
	// file grants from the other application are attached to this new project.
	if _, e = b.tx.Exec(`INSERT INTO chat_projects(id,name,instructions,mcp_server_ids,skill_choices,root_path,archived,memory_mode,created_at,updated_at)
 VALUES(?,?,?,'[]','{}',?,0,'default',?,?)`, id, p.Name, instructions, root, now(), now()); e != nil {
		return nil, false, e
	}
	if _, e = b.tx.Exec("INSERT INTO bq_project_roots(project_id,identity) VALUES(?,?)", id, identity); e != nil {
		return nil, false, e
	}
	b.count("projects")
	return id, true, b.link("project", group, id, "")
}

type importRecord struct {
	id, stamp string
	exists    bool
}

func (b *historyBatch) thread(ctx context.Context, t transfer.Thread) error {
	var id, rev string
	var exists bool
	e := b.tx.QueryRow(`SELECT a.target,a.revision,c.id IS NOT NULL FROM bq_import_map a LEFT JOIN chat_threads c ON c.id=a.target
 WHERE a.scope=? AND a.kind='thread' AND a.original=?`, b.scope, t.ID).
		Scan(&id, &rev, &exists)
	if e != nil && !errors.Is(e, sql.ErrNoRows) {
		return e
	}
	if e == nil && !b.req.Restore {
		if !exists {
			b.count("deleted")
			return nil
		}
		if t.Revision == rev {
			b.count("unchanged")
			return nil
		}
	}
	if len(t.Messages) == 0 {
		return changedImport
	}
	previous := map[string]importRecord{}
	if exists {
		entries, e := rows(b.tx, `SELECT l.original,l.local,l.stamp,m.id AS live FROM bq_import_messages l
   LEFT JOIN chat_messages m ON m.id=l.local AND m.thread_id=? WHERE l.scope=? AND l.thread=?`, id, b.scope, t.ID)
		if e != nil {
			return e
		}
		for _, item := range entries {
			previous[str(item, "original")] = importRecord{str(item, "local"), str(item, "stamp"), item["live"] != nil}
		}
		if !b.req.Restore {
			for _, msg := range t.Messages {
				if item, ok := previous[transfer.ID(msg.ID)]; ok && !item.exists {
					b.count("deleted")
					return nil
				}
			}
		}
	} else {
		project, ok, e := b.project(t.Group)
		if e != nil {
			return e
		}
		if !ok {
			b.count("deleted")
			return nil
		}
		id = randomID()[:32]
		created := t.Messages[0].At
		if created == 0 {
			created = t.Updated
		}
		if created == 0 {
			created = now()
		}
		if e = putThread(b.tx, M{"id": id, "title": t.Title, "projectId": project, "createdAt": created, "updatedAt": max(created, t.Updated), "archived": t.Archived,
			"modelType": "base", "modelId": "", "settings": M{"importedFrom": b.req.Source, "importedModel": t.Model}}); e != nil {
			return e
		}
		b.count("created")
	}
	// A source rewrite is a new branch. A reused message keeps all local edits.
	// Include the resolved parent in the stamp so descendants follow the branch.
	resolved := make(map[string]string, len(t.Messages))
	added := 0
	for _, msg := range t.Messages {
		if e := ctx.Err(); e != nil {
			return e
		}
		parent := resolved[msg.Parent]
		if msg.Parent != "" && parent == "" {
			return errors.New("会话分支不完整，请检查来源数据")
		}
		original := transfer.ID(msg.ID)
		stamp := transfer.ID(parent, encode(msg))
		prior := previous[original]
		if prior.exists && prior.stamp == stamp {
			resolved[msg.ID] = prior.id
			continue
		}
		mid := randomID()[:32]
		created := msg.At
		if created == 0 {
			created = t.Updated
		}
		if created == 0 {
			created = now()
		}
		row := M{
			"id":        mid,
			"threadId":  id,
			"role":      msg.Role,
			"content":   msg.Parts,
			"createdAt": created,
			"metadata":  M{"importedFrom": b.req.Source},
		}
		if parent != "" {
			row["parentId"] = parent
		}
		if e = putMessage(b.tx, row); e != nil {
			return e
		}
		if _, e = b.tx.Exec(`INSERT INTO bq_import_messages(scope,thread,original,local,stamp) VALUES(?,?,?,?,?)
   ON CONFLICT(scope,thread,original) DO UPDATE SET local=excluded.local,stamp=excluded.stamp`, b.scope, t.ID, original, mid, stamp); e != nil {
			return e
		}
		resolved[msg.ID] = mid
		added++
		b.count("messages")
	}
	if exists {
		if added > 0 {
			if _, e = b.tx.Exec("UPDATE chat_threads SET updated_at=max(coalesce(updated_at,created_at),?),modified_at=? WHERE id=?", t.Updated, now(), id); e != nil {
				return e
			}
			b.count("updated")
		} else {
			b.count("unchanged")
		}
	}
	return b.link("thread", t.ID, id, t.Revision)
}

func (b *historyBatch) setup(view *historyReview) error {
	if b.req.Instructions {
		if view.Instructions == "" {
			return changedImport
		}
		setting := M{"enabled": false, "share_external": false, "max_bytes": 32768}
		var raw string
		err := b.tx.QueryRow(`SELECT value_json FROM app_settings WHERE key='bq_chat-memory'`).Scan(&raw)
		if err == nil {
			if json.Unmarshal([]byte(raw), &setting) != nil || setting == nil {
				return errors.New("请先检查全局记忆设置")
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		text := strings.TrimSpace(str(setting, "text"))
		if !strings.Contains(text, view.Instructions) {
			if text != "" {
				text += "\n\n"
			}
			text += view.Instructions
			if len(text) > 32768 {
				return errors.New("合并后全局记忆超过 32768 字节，请缩短后重试")
			}
			setting["text"] = text
			if _, err = b.tx.Exec(`INSERT INTO app_settings(key,value_json,updated_at) VALUES('bq_chat-memory',?,datetime('now'))
    ON CONFLICT(key) DO UPDATE SET value_json=excluded.value_json,updated_at=excluded.updated_at`, encode(setting)); err != nil {
				return err
			}
			b.report["instructions"] = true
		}
	}
	for _, key := range b.req.Connectors {
		entry, ok := view.servers[key]
		if !ok || !b.req.ReviewConnectors || !b.service.cfg.Tools {
			return changedImport
		}
		var used bool
		e := b.tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM bq_connectors WHERE lower(json_extract(config,'$.display_name'))=lower(?))`, entry.name).
			Scan(&used)
		if e != nil {
			return e
		}
		if used {
			b.count("duplicates")
			continue
		}
		if e = b.service.writeImportedConnector(b.tx, "bqm-"+randomID(), entry); e != nil {
			return e
		}
		b.count("connectors")
	}
	return nil
}

func (s *Service) saveHistory(ctx context.Context, req *historyRequest, view *historyReview, automatic bool) (M, error) {
	if !s.owner() {
		return nil, noAccess
	}
	if req.Instructions {
		s.settingsMu.Lock()
		defer s.settingsMu.Unlock()
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return nil, e
	}
	b := historyBatch{
		service: s,
		tx:      tx,
		req:     req,
		scope:   req.id(),
		report: M{
			"created":    0,
			"projects":   0,
			"updated":    0,
			"messages":   0,
			"deleted":    0,
			"unchanged":  0,
			"connectors": 0,
			"duplicates": 0,
			"skipped":    view.Skipped,
		},
		groups: map[string]transfer.Project{},
	}
	defer func() {
		tx.Rollback()
		for _, undo := range b.cleanup {
			undo()
		}
	}()
	for _, p := range view.Projects {
		b.groups[p.ID] = p
	}
	selected := req.selection()
	matched := 0
	for _, thread := range view.Threads {
		if !selected(thread.ID, thread.Group) {
			continue
		}
		matched++
		if e := b.thread(ctx, thread); e != nil {
			return nil, e
		}
	}
	if !automatic {
		if matched == 0 && (req.Sync || !req.Instructions && len(req.Connectors) == 0) {
			return nil, errors.New("请选择会话或要导入的设置")
		}
		if e := b.setup(view); e != nil {
			return nil, e
		}
	}
	if !automatic && matched > 0 {
		_, e = tx.Exec(`INSERT INTO bq_import_sources(id,config_json,enabled,last,summary_json,error) VALUES(?,?,?,?,?,'')
    ON CONFLICT(id) DO UPDATE SET config_json=excluded.config_json,enabled=excluded.enabled,last=excluded.last,summary_json=excluded.summary_json,error=''`, b.scope, encode(req.historyPlan), req.Sync, now(), encode(b.report))
	} else if automatic {
		_, e = tx.Exec("UPDATE bq_import_sources SET last=?,summary_json=?,error='' WHERE id=?", now(), encode(b.report), b.scope)
	}
	if e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	b.cleanup = nil
	return b.report, nil
}
