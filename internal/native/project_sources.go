package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const projectLinkSelect = `SELECT f.id,project_id projectId,name displayName,path,identity,auto_sync autoSync,status,synced lastSyncedAt,failures failureCount,error,
 (SELECT count(*) FROM bq_project_sources s WHERE s.link=f.id) documentCount FROM bq_project_links f`

func publicProjectLink(link M) M {
	delete(link, "path")
	delete(link, "identity")
	link["autoSync"] = num(link, "autoSync") == 1
	return link
}

func (s *Service) projectLinks(ctx context.Context, id string) (M, error) {
	s.syncDueProjectLinks(ctx, id)
	all, e := rows(s.db, projectLinkSelect+" WHERE project_id=? ORDER BY f.rowid DESC", id)
	for _, link := range all {
		publicProjectLink(link)
	}
	return M{"linkedFolders": all}, e
}

func (s *Service) addProjectLink(ctx context.Context, id string, m M) (M, error) {
	s.workspace.sources.Lock()
	defer s.workspace.sources.Unlock()
	g, e := s.consumeFolder(str(m, "nativePathLease"))
	if e != nil {
		return nil, e
	}
	identity, e := g.identity()
	if e != nil {
		return nil, e
	}
	name := strings.TrimSpace(str(m, "displayName"))
	if name == "" {
		name = filepath.Base(g.path)
	}
	if !workspaceBaseName(name) {
		return nil, errors.New("请输入有效的目录名称")
	}
	if !scopeExists(s.db, "projects/"+id) {
		return nil, os.ErrNotExist
	}
	link := "bqf-" + randomID()
	if _, e = s.db.Exec("INSERT INTO bq_project_links(id,project_id,path,identity,name,auto_sync) VALUES(?,?,?,?,?,?)", link, id, g.path, identity, name, m["autoSync"] != false); e != nil {
		return nil, errors.New("关联失败，请检查此项目是否已关联同名目录")
	}
	return s.updateProjectIndex(ctx, link, true)
}

// Auto-sync is lazy. Opening the project or retrieving its sources notices
// changes without leaving a watcher on the user's folder while it is idle.
func (s *Service) syncDueProjectLinks(ctx context.Context, project string) {
	if !s.workspace.sources.TryLock() {
		return
	}
	defer s.workspace.sources.Unlock()
	due, e := rows(s.db, "SELECT id FROM bq_project_links WHERE project_id=? AND auto_sync=1 AND synced<?", project, now()-int64(15*time.Second/time.Millisecond))
	if e != nil {
		return
	}
	for _, item := range due {
		if ctx.Err() != nil || !s.owner() {
			return
		}
		_, _ = s.updateProjectIndex(ctx, str(item, "id"), false)
	}
}

func (s *Service) projectLinkAction(ctx context.Context, method string, parts []string, m M) (M, error) {
	s.workspace.sources.Lock()
	defer s.workspace.sources.Unlock()
	id := parts[1]
	link, e := one(s.db, projectLinkSelect+" WHERE f.id=?", id)
	if e != nil {
		return nil, e
	}
	scope := "projects/" + str(link, "projectId")
	switch {
	case len(parts) == 2 && method == "DELETE":
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		if _, e = tx.Exec("DELETE FROM bq_documents WHERE id IN (SELECT doc FROM bq_project_sources WHERE link=?)", id); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("DELETE FROM bq_project_links WHERE id=?", id); e != nil {
			return nil, e
		}
		if e = reindex(ctx, tx, scope); e != nil {
			return nil, e
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
		s.revoke(scope)
		return M{"ok": true}, nil
	case len(parts) == 2 && method == "PATCH":
		enabled, ok := m["autoSync"].(bool)
		if !ok {
			return nil, errors.New("请选择自动同步状态")
		}
		_, e = s.db.Exec("UPDATE bq_project_links SET auto_sync=? WHERE id=?", enabled, id)
		return M{"autoSync": enabled}, e
	case len(parts) == 3 && method == "POST" && (parts[2] == "sync" || parts[2] == "rebuild"):
		return s.updateProjectIndex(ctx, id, parts[2] == "rebuild")
	}
	return nil, errors.New("无效的关联目录请求")
}

func (s *Service) updateProjectIndex(ctx context.Context, id string, force bool) (M, error) {
	link, e := one(s.db, projectLinkSelect+" WHERE f.id=?", id)
	if e != nil {
		return nil, e
	}
	failures, err := s.indexProjectFolder(ctx, link, force)
	var problem any
	status := "completed"
	if err != nil {
		status, problem = "error", err.Error()
	} else if failures > 0 {
		problem = fmt.Sprintf("%d 份文档未能提取正文", failures)
	}
	if _, e = s.db.Exec("UPDATE bq_project_links SET status=?,synced=?,failures=?,error=? WHERE id=?", status, now(), failures, problem, id); e != nil {
		return nil, e
	}
	updated, e := one(s.db, projectLinkSelect+" WHERE f.id=?", id)
	if e != nil {
		return nil, e
	}
	return publicProjectLink(updated), nil
}

type linkedDocument struct{ path, version, text string }

// Parse first, then apply all changes and rebuild the affected scope in a
// single transaction. Unmounted folders keep their previous searchable index.
func (s *Service) indexProjectFolder(ctx context.Context, link M, force bool) (int, error) {
	dir, e := openPickedFolder(str(link, "path"), str(link, "identity"))
	if e != nil {
		return 0, e
	}
	defer dir.Close()
	id, scope := str(link, "id"), "projects/"+str(link, "projectId")
	current, e := rows(s.db, "SELECT doc,path,fingerprint FROM bq_project_sources WHERE link=?", id)
	if e != nil {
		return 0, e
	}
	previous := map[string]M{}
	for _, doc := range current {
		previous[str(doc, "path")] = doc
	}
	files := []linkedDocument{}
	scanned, failures, total := 0, 0, 0
	e = fs.WalkDir(dir.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return errors.New("无法完整读取目录，已保留旧索引")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == "." {
			return nil
		}
		scanned++
		if scanned > 50000 {
			return errors.New("目录文件过多，请选择更小的目录")
		}
		if !projectVisible(entry.Name(), false) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || !documentExtension(path) {
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			failures++
			return nil
		}
		version := workspaceFingerprint(info)
		if !force && str(previous[path], "fingerprint") == version {
			delete(previous, path)
			return nil
		}
		if info.Size() > 8<<20 {
			failures++
			return nil
		}
		file, err := openWorkspaceFile(dir, path)
		if err != nil {
			failures++
			return nil
		}
		doc, err := decodeKnowledgeFile(ctx, path, file)
		st, statErr := file.Stat()
		file.Close()
		if statErr != nil || workspaceFingerprint(st) != version {
			return projectConflict
		}
		if err != nil {
			failures++
			return nil
		}
		total += len(doc.text)
		if total > 8<<20 || len(files) >= 2048 {
			return errors.New("此目录内容超出项目索引限制，请拆分目录")
		}
		files = append(files, linkedDocument{path, version, doc.text})
		return nil
	})
	if e != nil {
		return failures, e
	}
	if len(previous) == 0 && len(files) == 0 {
		return failures, nil
	}
	if !s.owner() {
		return failures, noAccess
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return failures, e
	}
	defer tx.Rollback()
	for _, v := range previous {
		if _, e = tx.Exec("DELETE FROM bq_documents WHERE id=? AND scope=?", v["doc"], scope); e != nil {
			return failures, e
		}
	}
	for _, f := range files {
		doc, _, e := putKnowledgeDocument(ctx, tx, scope, str(link, "displayName")+"/"+f.path, f.text)
		if e != nil {
			return failures, e
		}
		if _, e = tx.Exec("INSERT INTO bq_project_sources(doc,link,path,fingerprint) VALUES(?,?,?,?)", doc, id, f.path, f.version); e != nil {
			return failures, e
		}
	}
	if e = reindex(ctx, tx, scope); e != nil {
		return failures, e
	}
	if e = tx.Commit(); e == nil {
		s.revoke(scope)
	}
	return failures, e
}

func (s *Service) projectDocumentURL(id string) (M, error) {
	item, e := one(s.db, `SELECT d.scope FROM bq_documents d JOIN bq_project_sources s ON s.doc=d.id WHERE d.id=?`, id)
	if e != nil {
		return nil, e
	}
	project, ok := strings.CutPrefix(str(item, "scope"), "projects/")
	if !ok {
		return nil, os.ErrNotExist
	}
	return M{"url": "/api/chat/projects/" + url.PathEscape(project) + "/documents/" + url.PathEscape(id)}, nil
}

func (s *Service) projectDocument(w http.ResponseWriter, r *http.Request, project, id string) (any, error) {
	item, e := one(s.db, `SELECT d.filename,s.original,s.path,s.fingerprint,l.path folder,l.identity FROM bq_documents d JOIN bq_project_sources s ON s.doc=d.id LEFT JOIN bq_project_links l ON s.link=l.id WHERE d.id=? AND d.scope=?`, id, "projects/"+project)
	if e != nil {
		return nil, e
	}
	name := filepath.Base(str(item, "filename"))
	if b, ok := item["original"].([]byte); ok {
		return serveWorkspaceFile(w, r, bytes.NewReader(b), name, workspaceType(name), false)
	}
	dir, e := openPickedFolder(str(item, "folder"), str(item, "identity"))
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	f, e := openWorkspaceFile(dir, str(item, "path"))
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if st, e := f.Stat(); e != nil || workspaceFingerprint(st) != str(item, "fingerprint") {
		return nil, projectConflict
	}
	return serveWorkspaceFile(w, r, f, name, workspaceType(name), false)
}
