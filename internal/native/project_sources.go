package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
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

const sourceLinks = `(SELECT id,'projects/'||project_id scope,project_id projectId,NULL kbId,name displayName,path,identity,auto_sync,status,synced,failures,error,ocr,language,server_id FROM bq_project_links
 UNION ALL SELECT id,'knowledge-bases/'||book_id,NULL,book_id,name,path,identity,auto_sync,status,synced,failures,error,ocr,language,server_id FROM bq_book_links)`

const projectLinkSelect = `SELECT f.id,scope,projectId,kbId,displayName,path,identity,auto_sync autoSync,status,synced lastSyncedAt,failures failureCount,error,ocr,language,server_id serverId,
 (SELECT COUNT(*) FROM bq_project_sources s WHERE COALESCE(s.link,s.book_link)=f.id) documentCount FROM ` + sourceLinks + ` f`

func sourceTable(id string) string {
	if strings.HasPrefix(id, "bqfb-") {
		return "bq_book_links"
	}
	return "bq_project_links"
}

func publicProjectLink(link M) M {
	delete(link, "path")
	delete(link, "identity")
	delete(link, "serverId")
	link["autoSync"] = num(link, "autoSync") == 1
	link["ocr"] = num(link, "ocr") == 1
	if link["status"] == "running" {
		link["activeJobId"] = link["id"]
	}
	return link
}

func (s *Service) sourceFolders() map[string]M {
	result := map[string]M{}
	if s.member != nil {
		return result
	}
	raw := strings.TrimSpace(os.Getenv("BQTRAIN_RAG_SOURCE_FOLDERS"))
	folders := []string{}
	if strings.HasPrefix(raw, "[") {
		if json.Unmarshal([]byte(raw), &folders) != nil {
			return result
		}
	} else {
		folders = filepath.SplitList(raw)
	}
	for _, name := range folders {
		if !filepath.IsAbs(name) || filepath.Dir(name) == name {
			continue
		}
		path, e := filepath.EvalSymlinks(name)
		if e != nil {
			continue
		}
		st, e := os.Lstat(path)
		if e != nil || !st.IsDir() {
			continue
		}
		id := fmt.Sprintf("%x", sha256.Sum256([]byte(path)))[:24]
		result[id] = M{"id": id, "displayName": filepath.Base(path), "path": path}
	}
	return result
}

func (s *Service) sourceLease(m M) (folderGrant, error) {
	token := str(m, "nativePathLease")
	if key := str(m, "serverFolderId"); key != "" {
		path := str(s.sourceFolders()[key], "path")
		if path == "" || token != "" {
			return folderGrant{}, noAccess
		}
		var e error
		token, e = s.GrantFolder(path)
		if e != nil {
			return folderGrant{}, e
		}
	}
	return s.consumeFolder(token)
}

func (s *Service) sourceList(ctx context.Context, scope string) (M, error) {
	if !scopeExists(s.db, scope) {
		return nil, os.ErrNotExist
	}
	s.syncDueSources(ctx, scope)
	all, e := rows(s.db, projectLinkSelect+" WHERE scope=? ORDER BY displayName", scope)
	for _, link := range all {
		publicProjectLink(link)
	}
	return M{"linkedFolders": all}, e
}

func (s *Service) addSourceLink(ctx context.Context, kind, id string, m M) (M, error) {
	if s.member != nil || ctx.Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	s.workspace.sources.Lock()
	defer s.workspace.sources.Unlock()
	g, e := s.sourceLease(m)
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
	if !scopeExists(s.db, kind+"/"+id) {
		return nil, os.ErrNotExist
	}
	link, field := "bqf-"+randomID(), "project_id"
	if kind == "knowledge-bases" {
		link, field = "bqfb-"+randomID(), "book_id"
	}
	language := str(m, "language")
	if len(language) > 64 {
		return nil, noAccess
	}
	q := "INSERT INTO " + sourceTable(
		link,
	) + "(id," + field + ",path,identity,name,auto_sync,ocr,language,server_id) VALUES(?,?,?,?,?,?,?,?,?)"
	if _, e = s.db.Exec(q, link, id, g.path, identity, name, m["autoSync"] != false, m["ocr"] == true, language, str(m, "serverFolderId")); e != nil {
		return nil, errors.New("目录或名称已关联，请检查已有资料")
	}
	if m["background"] == true {
		return s.queueSource(link, true)
	}
	return s.updateProjectIndex(ctx, link, true)
}

func (s *Service) syncDueProjectLinks(ctx context.Context, project string) {
	s.syncDueSources(ctx, "projects/"+project)
}

func (s *Service) syncDueSources(ctx context.Context, scope string) {
	if !s.workspace.sources.TryLock() {
		return
	}
	defer s.workspace.sources.Unlock()
	due, e := rows(
		s.db,
		"SELECT id FROM "+sourceLinks+" WHERE scope=? AND auto_sync=1 AND status!='running' AND synced<?",
		scope,
		now()-15000,
	)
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
	if len(parts) == 3 && method == "POST" && parts[2] == "cancel" {
		fn, ok := s.workspace.syncJobs.Load(parts[1])
		if ok {
			fn.(context.CancelFunc)()
		}
		return M{"cancelled": ok}, nil
	}
	s.workspace.sources.Lock()
	defer s.workspace.sources.Unlock()
	id := parts[1]
	link, e := one(s.db, projectLinkSelect+" WHERE f.id=?", id)
	if e != nil {
		return nil, e
	}
	scope := str(link, "scope")
	switch {
	case len(parts) == 2 && method == "DELETE":
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		if _, e = tx.Exec("DELETE FROM bq_documents WHERE id IN (SELECT doc FROM bq_project_sources WHERE COALESCE(link,book_link)=?)", id); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("DELETE FROM "+sourceTable(id)+" WHERE id=?", id); e != nil {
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
		_, e = s.db.Exec("UPDATE "+sourceTable(id)+" SET auto_sync=? WHERE id=?", enabled, id)
		return M{"autoSync": enabled}, e
	case len(parts) == 3 && method == "POST" && (parts[2] == "sync" || parts[2] == "rebuild"):
		if m["background"] == true {
			return s.queueSource(id, parts[2] == "rebuild")
		}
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
		if errors.Is(err, context.Canceled) {
			status, problem = "cancelled", "已取消同步，保留上一次的索引"
		}
	} else if failures > 0 {
		problem = fmt.Sprintf("%d 份文档未能提取正文", failures)
	}
	if _, e = s.db.Exec("UPDATE "+sourceTable(id)+" SET status=?,synced=?,failures=?,error=? WHERE id=?", status, now(), failures, problem, id); e != nil {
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
	if key := str(link, "serverId"); key != "" && str(s.sourceFolders()[key], "path") != str(link, "path") {
		return 0, errors.New("服务端已撤回该来源目录")
	}
	dir, e := openPickedFolder(str(link, "path"), str(link, "identity"))
	if e != nil {
		return 0, e
	}
	defer dir.Close()
	id, scope := str(link, "id"), str(link, "scope")
	ocr := num(link, "ocr") == 1
	current, e := rows(s.db, "SELECT doc,path,fingerprint FROM bq_project_sources WHERE COALESCE(link,book_link)=?", id)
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
		if !entry.Type().IsRegular() || !(documentExtension(path) || ocr && imageDocument(path)) {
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
			delete(previous, path)
			failures++
			return nil
		}
		file, err := openWorkspaceFile(dir, path)
		if err != nil {
			failures++
			return nil
		}
		doc, err := s.linkedDocument(ctx, path, file, ocr, str(link, "language"))
		st, statErr := file.Stat()
		file.Close()
		if statErr != nil || workspaceFingerprint(st) != version {
			return projectConflict
		}
		if err != nil {
			delete(previous, path)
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
	if ctx.Err() != nil {
		return failures, ctx.Err()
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
		column := "link"
		if link["kbId"] != nil {
			column = "book_link"
		}
		if _, e = tx.Exec("INSERT INTO bq_project_sources(doc,"+column+",path,fingerprint) VALUES(?,?,?,?)", doc, id, f.path, f.version); e != nil {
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
	if strings.HasPrefix(str(item, "scope"), "knowledge-bases/") {
		return M{"url": "/api/rag/documents/" + url.PathEscape(id) + "/download"}, nil
	}
	project, ok := strings.CutPrefix(str(item, "scope"), "projects/")
	if !ok {
		return nil, os.ErrNotExist
	}
	return M{"url": "/api/chat/projects/" + url.PathEscape(project) + "/documents/" + url.PathEscape(id)}, nil
}

func (s *Service) projectDocument(w http.ResponseWriter, r *http.Request, project, id string) (any, error) {
	return s.sourceDocument(w, r, "projects/"+project, id)
}
func (s *Service) sourceDocument(w http.ResponseWriter, r *http.Request, scope, id string) (any, error) {
	item, e := one(
		s.db,
		`SELECT d.filename,s.original,s.path,s.fingerprint,l.path folder,l.identity,l.server_id serverId FROM bq_documents d JOIN bq_project_sources s ON s.doc=d.id LEFT JOIN `+sourceLinks+` l ON COALESCE(s.link,s.book_link)=l.id WHERE d.id=? AND d.scope=?`,
		id,
		scope,
	)
	if e != nil {
		return nil, e
	}
	name := filepath.Base(str(item, "filename"))
	if b, ok := item["original"].([]byte); ok {
		return serveWorkspaceFile(w, r, bytes.NewReader(b), name, workspaceType(name), false)
	}
	if key := str(item, "serverId"); key != "" && str(s.sourceFolders()[key], "path") != str(item, "folder") {
		return nil, noAccess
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

// Called under the source lock. Only one scan at a time commits changes,
// while other pages stay free to read the last complete index.
func (s *Service) queueSource(id string, force bool) (M, error) {
	ctx, cancel := context.WithCancel(s.ctx)
	if _, exists := s.workspace.syncJobs.LoadOrStore(id, cancel); exists {
		cancel()
		return nil, errors.New("此文件夹正在同步")
	}
	_, e := s.db.Exec("UPDATE "+sourceTable(id)+" SET status='running',error=NULL WHERE id=?", id)
	if e != nil {
		cancel()
		s.workspace.syncJobs.Delete(id)
		return nil, e
	}
	s.wg.Go(func() {
		defer cancel()
		s.workspace.sources.Lock()
		defer s.workspace.sources.Unlock()
		defer s.workspace.syncJobs.Delete(id)
		_, _ = s.updateProjectIndex(ctx, id, force)
	})
	return M{"id": id, "status": "running", "activeJobId": id}, nil
}

func (s *Service) watchSources() {
	// A previous process could have stopped while scanning. There are no
	// partial index updates because replacements are one transaction.
	for _, table := range []string{"bq_project_links", "bq_book_links"} {
		_, _ = s.db.Exec("UPDATE " + table + " SET status='cancelled',error='上一次同步已中断' WHERE status='running'")
	}
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
			if !s.owner() || !s.workspace.sources.TryLock() {
				continue
			}
			pending, e := rows(
				s.db,
				"SELECT id FROM "+sourceLinks+" WHERE auto_sync=1 AND status!='running' AND synced<? ORDER BY synced LIMIT 4",
				now()-55000,
			)
			if e == nil {
				for _, item := range pending {
					if s.ctx.Err() == nil {
						_, _ = s.queueSource(str(item, "id"), false)
					}
				}
			}
			s.workspace.sources.Unlock()
		}
	}
}
