package native

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Project roots are created by this backend. Legacy projects may also have
// paths, but those paths are never accepted as new local grants.
const managedProjectCondition = `EXISTS (SELECT 1 FROM bq_project_roots b WHERE b.project_id=p.id) AND COALESCE(p.working_folder,'')=''`

type workspaceState struct {
	scratch    [32]sync.Mutex
	grantsMu   sync.Mutex
	grants     map[string]folderGrant
	contexts   map[string]projectContextGrant
	projects   sync.RWMutex
	library    sync.Mutex
	thumbnails sync.Mutex
	sources    sync.Mutex
	syncJobs   sync.Map
}

type folderGrant struct {
	path    string
	info    os.FileInfo
	expires time.Time
}

func (s *Service) initWorkspace() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(groupSchema + `
CREATE TABLE IF NOT EXISTS bq_project_roots(project_id TEXT PRIMARY KEY REFERENCES chat_projects(id) ON DELETE CASCADE,identity TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS bq_project_memory(scope TEXT PRIMARY KEY,text TEXT NOT NULL,revision TEXT NOT NULL);
CREATE TRIGGER IF NOT EXISTS bq_clear_project_memory AFTER DELETE ON chat_projects BEGIN
 DELETE FROM bq_project_memory WHERE scope='projects/'||OLD.id;
END;
CREATE TABLE IF NOT EXISTS bq_git_worktrees(project_id TEXT PRIMARY KEY REFERENCES chat_projects(id) ON DELETE CASCADE,main_dir TEXT NOT NULL,identity TEXT NOT NULL,git_dir TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS bq_git_saved(project_id TEXT NOT NULL REFERENCES chat_projects(id) ON DELETE CASCADE,sha TEXT NOT NULL,head TEXT NOT NULL,identity TEXT NOT NULL,PRIMARY KEY(project_id,sha));
CREATE TABLE IF NOT EXISTS bq_project_links(id TEXT PRIMARY KEY,project_id TEXT NOT NULL REFERENCES chat_projects(id) ON DELETE CASCADE,path TEXT NOT NULL,identity TEXT NOT NULL,name TEXT NOT NULL,auto_sync INTEGER NOT NULL,status TEXT NOT NULL DEFAULT 'idle',synced INTEGER NOT NULL DEFAULT 0,failures INTEGER NOT NULL DEFAULT 0,error TEXT,UNIQUE(project_id,path),UNIQUE(project_id,name));
CREATE TABLE IF NOT EXISTS bq_book_links(id TEXT PRIMARY KEY,book_id TEXT NOT NULL REFERENCES bq_books(id) ON DELETE CASCADE,path TEXT NOT NULL,identity TEXT NOT NULL,name TEXT NOT NULL,auto_sync INTEGER NOT NULL,status TEXT NOT NULL DEFAULT 'idle',synced INTEGER NOT NULL DEFAULT 0,failures INTEGER NOT NULL DEFAULT 0,error TEXT,ocr INTEGER NOT NULL DEFAULT 0,language TEXT,server_id TEXT,UNIQUE(book_id,path),UNIQUE(book_id,name));
CREATE TABLE IF NOT EXISTS bq_project_sources(doc TEXT PRIMARY KEY REFERENCES bq_documents(id) ON DELETE CASCADE,link TEXT REFERENCES bq_project_links(id) ON DELETE CASCADE,path TEXT,fingerprint TEXT,original BLOB,UNIQUE(link,path));
CREATE TABLE IF NOT EXISTS library_folders(id TEXT PRIMARY KEY,name TEXT NOT NULL,parent_id TEXT,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS library_entries(item_id TEXT PRIMARY KEY,name TEXT,favorite INTEGER NOT NULL DEFAULT 0,folder_id TEXT,updated_at INTEGER NOT NULL,opened_at INTEGER,fingerprint TEXT);
CREATE TABLE IF NOT EXISTS library_uploads(id TEXT PRIMARY KEY,name TEXT NOT NULL,content_type TEXT NOT NULL,size_bytes INTEGER NOT NULL,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL);
`); err != nil {
		return err
	}

	for table, fields := range map[string][]string{
		"chat_projects":      {"mcp_server_ids TEXT", "root_path TEXT", "working_folder TEXT", "working_folder_identity TEXT", "working_folder_stable_identity TEXT", "sandbox_working_folder INTEGER NOT NULL DEFAULT 0", "folder_skills INTEGER NOT NULL DEFAULT 0", "skill_choices TEXT", "memory_mode TEXT NOT NULL DEFAULT 'default'"},
		"bq_project_links":   {"ocr INTEGER NOT NULL DEFAULT 0", "language TEXT", "server_id TEXT"},
		"bq_project_sources": {"book_link TEXT REFERENCES bq_book_links(id) ON DELETE CASCADE"},
		"library_entries":    {"opened_at INTEGER", "fingerprint TEXT"},
	} {
		info, err := rows(tx, "PRAGMA table_info("+table+")")
		if err != nil {
			return err
		}
		exists := map[string]bool{}
		for _, col := range info {
			exists[str(col, "name")] = true
		}
		for _, field := range fields {
			name, _, _ := strings.Cut(field, " ")
			if !exists[name] {
				if _, err = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + field); err != nil {
					return err
				}
			}
		}
	}
	if _, err = tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS bq_book_doc_path ON bq_project_sources(book_link,path) WHERE book_link IS NOT NULL"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) workspaceKnowledgeRoute(r *http.Request, p string, m M) bool {
	if tail, ok := strings.CutPrefix(p, "rag/threads/"); ok {
		id, _, _ := strings.Cut(tail, "/")
		var projectThread bool
		e := s.db.QueryRow("SELECT project_id IS NOT NULL FROM chat_threads WHERE id=?", id).Scan(&projectThread)
		return e == nil && projectThread
	}
	return strings.HasPrefix(p, "rag/projects/") || strings.HasPrefix(p, "rag/linked-folders/bqf-") ||
		strings.HasPrefix(
			p,
			"rag/documents/bqd-",
		) || p == "rag/linked-folders" && r.URL.Query().Get("scope_type") == "project" ||
		p == "rag/search" && str(m, "project_id") != "" && str(m, "kb_id") == ""
}

func beneath(parent, target string) bool {
	rel, e := filepath.Rel(parent, target)
	return e == nil && filepath.IsLocal(rel)
}

func workspaceContains(parent os.FileInfo, path string) bool {
	for {
		info, e := os.Stat(path)
		if e != nil {
			return true
		}
		if os.SameFile(parent, info) {
			return true
		}
		next := filepath.Dir(path)
		if next == path {
			return false
		}
		path = next
	}
}

// GrantFolder is only called by the desktop picker. No HTTP handler accepts
// an arbitrary server path in place of a one-shot grant.
func (s *Service) GrantFolder(path string) (string, error) {
	if !s.owner() {
		return "", noAccess
	}
	if !filepath.IsAbs(path) {
		return "", errors.New("请选择本机目录")
	}
	path, e := filepath.EvalSymlinks(path)
	if e != nil {
		return "", e
	}
	root, e := filepath.EvalSymlinks(s.root)
	if e != nil {
		return "", e
	}
	info, e := os.Lstat(path)
	app, appErr := os.Stat(root)
	if e != nil || appErr != nil || !info.IsDir() || workspaceContains(app, path) || workspaceContains(info, root) ||
		filepath.Dir(path) == path {
		return "", errors.New("不可关联应用数据目录、其上级或子目录")
	}
	w := &s.workspace
	w.grantsMu.Lock()
	defer w.grantsMu.Unlock()
	if w.grants == nil {
		w.grants = map[string]folderGrant{}
	}
	for key, g := range w.grants {
		if time.Now().After(g.expires) {
			delete(w.grants, key)
		}
	}
	token := randomID()
	w.grants[token] = folderGrant{path, info, time.Now().Add(time.Minute)}
	return token, nil
}

func (s *Service) consumeFolder(token string) (folderGrant, error) {
	w := &s.workspace
	w.grantsMu.Lock()
	g, ok := w.grants[token]
	delete(w.grants, token)
	w.grantsMu.Unlock()
	if ok && s.owner() && time.Now().Before(g.expires) {
		if info, e := os.Lstat(g.path); e == nil && info.IsDir() && os.SameFile(info, g.info) {
			return g, nil
		}
	}
	return folderGrant{}, errors.New("目录授权已失效，请重新选择文件夹")
}

func (s *Service) workspaceHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	var v any
	var e error
	if strings.HasPrefix(p, "chat/projects") {
		v, e = s.projectsHTTP(w, r, strings.TrimPrefix(strings.TrimPrefix(p, "chat/projects"), "/"), m)
	} else {
		v, e = s.libraryHTTP(w, r, strings.TrimPrefix(strings.TrimPrefix(p, "library"), "/"), m)
	}
	switch {
	case errors.Is(e, os.ErrNotExist):
		fail(w, http.StatusNotFound, errors.New("文件或记录不存在"))
	case errors.Is(e, os.ErrPermission):
		fail(w, http.StatusForbidden, errors.New("没有访问此文件的权限"))
	case errors.Is(e, projectConflict):
		fail(w, http.StatusConflict, e)
	case errors.Is(e, os.ErrExist):
		fail(w, http.StatusConflict, errors.New("同名文件或记录已存在"))
	default:
		return v, e
	}
	return nil, sent
}
