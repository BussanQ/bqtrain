package native

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

// These folders are metadata only. Grouping a project never moves its Git
// worktree, attachments or linked files, and never grants another tool access.
const groupSchema = `
CREATE TABLE IF NOT EXISTS bq_project_groups(
 id TEXT PRIMARY KEY, name TEXT NOT NULL, parent TEXT REFERENCES bq_project_groups(id) ON DELETE SET NULL,
 updated INTEGER NOT NULL, version TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS bq_project_group_parent ON bq_project_groups(parent);
CREATE TABLE IF NOT EXISTS bq_project_placement(
 project TEXT PRIMARY KEY REFERENCES chat_projects(id) ON DELETE CASCADE,
 group_id TEXT REFERENCES bq_project_groups(id) ON DELETE SET NULL,
 pinned INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS bq_thread_reads(thread TEXT PRIMARY KEY REFERENCES chat_threads(id) ON DELETE CASCADE, seen INTEGER NOT NULL);
`
const groupFields = "SELECT id,name,parent AS parentId,version,updated AS updatedAt FROM bq_project_groups"

func listGroups(db reader) ([]M, error) {
	return rows(db, groupFields+" ORDER BY name COLLATE NOCASE,id")
}

func checkParent(tx *sql.Tx, id, parent string) error {
	height := 0
	if id != "" {
		if e := tx.QueryRow(`WITH RECURSIVE children(id,depth) AS (SELECT id,0 FROM bq_project_groups WHERE id=?
    UNION ALL SELECT g.id,c.depth+1 FROM bq_project_groups g JOIN children c ON g.parent=c.id WHERE c.depth<32)
    SELECT COALESCE(MAX(depth),0) FROM children`, id).Scan(&height); e != nil {
			return e
		}
	}
	for parent != "" {
		height++
		if height >= 32 || parent == id {
			return errors.New("文件夹不能包含自身，最多嵌套 32 层")
		}
		row, e := one(tx, groupFields+" WHERE id=?", parent)
		if e != nil {
			return errors.New("上级文件夹已不存在")
		}
		parent = str(row, "parentId")
	}
	return nil
}

func (s *Service) projectGroups(r *http.Request, m M) (M, error) {
	if !s.owner() || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	if r.Method == "GET" {
		items, e := listGroups(s.db)
		return M{"folders": items}, e
	}
	s.workspace.projects.Lock()
	defer s.workspace.projects.Unlock()
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	id := str(m, "id")
	var entry M
	if r.Method != "POST" {
		entry, e = one(tx, groupFields+" WHERE id=?", id)
		if e != nil || m["version"] != entry["version"] {
			return nil, projectConflict
		}
	}
	switch r.Method {
	case "DELETE":
		// Promote children instead of cascading a delete through the tree.
		if _, e = tx.Exec("UPDATE bq_project_groups SET parent=?,updated=?,version=? WHERE parent=?", entry["parentId"], now(), randomID(), id); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("UPDATE bq_project_placement SET group_id=? WHERE group_id=?", entry["parentId"], id); e != nil {
			return nil, e
		}
		if _, e = tx.Exec("DELETE FROM bq_project_groups WHERE id=?", id); e != nil {
			return nil, e
		}
		return M{"deleted": true}, tx.Commit()
	case "PATCH", "POST":
		if r.Method == "POST" {
			var count int
			if e = tx.QueryRow("SELECT count(*) FROM bq_project_groups").Scan(&count); e != nil {
				return nil, e
			}
			if count >= 4096 {
				return nil, errors.New("文件夹已达上限")
			}
			id = randomID()
		}
	default:
		return nil, pass
	}
	name := str(entry, "name")
	if _, ok := m["name"]; ok {
		name = strings.TrimSpace(str(m, "name"))
	}
	if name == "" || utf8.RuneCountInString(name) > 128 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, errors.New("文件夹名称需为 1 至 128 字")
	}
	parent := str(entry, "parentId")
	if _, ok := m["parentId"]; ok {
		parent = str(m, "parentId")
	}
	if e = checkParent(tx, id, parent); e != nil {
		return nil, e
	}
	var exists bool
	if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_project_groups WHERE COALESCE(parent,'')=? AND name=? COLLATE NOCASE AND id<>?)", parent, name, id).Scan(&exists); e != nil {
		return nil, e
	}
	if exists {
		return nil, errors.New("同级文件夹名称已存在")
	}
	if _, e = tx.Exec(`INSERT INTO bq_project_groups(id,name,parent,updated,version) VALUES(?,?,NULLIF(?,''),?,?)
 ON CONFLICT(id) DO UPDATE SET name=excluded.name,parent=excluded.parent,version=excluded.version,updated=excluded.updated`, id, name, parent, now(), randomID()); e != nil {
		return nil, e
	}
	result, e := one(tx, groupFields+" WHERE id=?", id)
	if e != nil {
		return nil, e
	}
	return result, tx.Commit()
}

func placeProject(tx *sql.Tx, id string, m M) error {
	_, move := m["folderId"]
	_, pin := m["pinned"]
	if !move && !pin {
		return nil
	}
	if _, e := tx.Exec("INSERT OR IGNORE INTO bq_project_placement(project) VALUES(?)", id); e != nil {
		return e
	}
	if move {
		if _, ok := m["folderId"].(string); !ok && m["folderId"] != nil {
			return projectConflict
		}
		if _, e := tx.Exec("UPDATE bq_project_placement SET group_id=NULLIF(?,'') WHERE project=?", str(m, "folderId"), id); e != nil {
			return errors.New("所选项目文件夹已不存在")
		}
	}
	if pin {
		v, ok := m["pinned"].(bool)
		if !ok {
			return projectConflict
		}
		if _, e := tx.Exec("UPDATE bq_project_placement SET pinned=? WHERE project=?", v, id); e != nil {
			return e
		}
	}
	return nil
}
func (s *Service) projectPlacement(id string, m M) (M, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = placeProject(tx, id, m); e != nil {
		return nil, e
	}
	row, e := readProject(tx, id)
	if e != nil {
		return nil, e
	}
	return publicProject(row), tx.Commit()
}

func (s *Service) markThread(thread string, m M) (M, error) {
	var e error
	if m["unread"] == true {
		_, e = s.db.Exec("INSERT OR REPLACE INTO bq_thread_reads(thread,seen) VALUES(?,0)", thread)
	} else {
		_, e = s.db.Exec("INSERT OR REPLACE INTO bq_thread_reads(thread,seen) SELECT id,MAX(?,coalesce(updated_at,created_at)) FROM chat_threads WHERE id=?", now(), thread)
	}
	return M{"unread": m["unread"] == true}, e
}
