package native

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const projectColumns = `SELECT p.id,p.name,placement.group_id folderId,coalesce(placement.pinned,0) pinned,coalesce(p.instructions,'') instructions,
 CASE WHEN json_valid(p.mcp_server_ids) THEN p.mcp_server_ids END mcpServerIds_json,
 CASE WHEN json_valid(p.skill_choices) THEN p.skill_choices ELSE '{}' END skillChoices_json,
 p.folder_skills folderSkills,p.memory_mode memoryMode,p.sandbox_working_folder sandboxWorkingFolder,
 p.archived,p.created_at createdAt,p.updated_at updatedAt,p.root_path rootPath,
 p.working_folder workingFolder,p.working_folder_identity folderIdentity,b.identity managedIdentity,
 EXISTS(SELECT 1 FROM bq_git_worktrees w WHERE w.project_id=p.id) worktree,
 MAX(p.updated_at,COALESCE((SELECT MAX(COALESCE(t.updated_at,t.created_at)) FROM chat_threads t WHERE t.project_id=p.id AND t.archived=0),0)) lastActivityAt
 FROM chat_projects p LEFT JOIN bq_project_roots b ON p.id=b.project_id LEFT JOIN bq_project_placement placement ON placement.project=p.id`

var projectIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.:-]{0,127}$`)
var projectConflict = errors.New("项目或文件已变更，请刷新后重试")

func readProject(db reader, id string) (M, error) {
	ps, e := rows(db, projectColumns+" WHERE p.id=?", id)
	if e != nil {
		return nil, e
	}
	if len(ps) == 0 {
		return nil, os.ErrNotExist
	}
	return ps[0], nil
}

func publicProject(p M) M {
	p["pinned"] = p["pinned"] == true || num(p, "pinned") == 1
	p["worktree"] = p["worktree"] == true || num(p, "worktree") == 1
	p["canDeleteFiles"] = str(p, "managedIdentity") != "" && p["worktree"] != true
	p["folderSkills"], p["sandboxWorkingFolder"] = num(p, "folderSkills") != 0, num(p, "sandboxWorkingFolder") != 0
	if d := str(p, "rootPath"); d != "" {
		p["sandboxPath"] = join(d, "sandbox")
	}
	if d := str(p, "workingFolder"); d != "" {
		p["workingFolderDisplay"] = d
		status := "unavailable"
		if dir, err := openPickedFolder(d, str(p, "folderIdentity")); err == nil {
			if st, e := dir.Lstat(".git"); e == nil && st.IsDir() {
				if repo, e := dir.OpenRoot(".git"); e == nil {
					if actual, e := repo.Stat("."); e == nil && os.SameFile(st, actual) {
						if file, e := openWorkspaceFile(repo, "HEAD"); e == nil {
							b, _ := io.ReadAll(io.LimitReader(file, 1024))
							file.Close()
							if head, ok := strings.CutPrefix(strings.TrimSpace(string(b)), "ref: refs/heads/"); ok {
								p["workingFolderBranch"] = head
							}
						}
					}
					repo.Close()
				}
			}
			dir.Close()
			status = "ok"
		}
		p["workingFolderStatus"] = status
	}
	delete(p, "folderIdentity")
	delete(p, "managedIdentity")
	return p
}

func rootIdentity(root *os.Root) (string, error) {
	f, e := root.Open(".")
	if e != nil {
		return "", e
	}
	defer f.Close()
	return workspaceIdentity(f)
}

func openPickedFolder(path, identity string) (*os.Root, error) {
	bad := errors.New("所选文件夹已移动或更换，请重新关联")
	if !filepath.IsAbs(path) || identity == "" {
		return nil, bad
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, bad
	}
	id, err := rootIdentity(root)
	if err == nil && id == identity {
		return root, nil
	}
	root.Close()
	return nil, bad
}

func (g folderGrant) identity() (string, error) {
	dir, e := os.Open(g.path)
	if e != nil {
		return "", e
	}
	defer dir.Close()
	info, e := dir.Stat()
	if e != nil || !os.SameFile(info, g.info) {
		return "", projectConflict
	}
	return workspaceIdentity(dir)
}

const projectHome = "documents/projects"

// Resolve legacy workspaces only below the desktop's own documents folder.
// No path supplied in a request becomes an application-owned workspace.
func (s *Service) openProjectHome(parent string, create bool) (*os.Root, error) {
	home, e := os.OpenRoot(s.root)
	if e != nil {
		return nil, e
	}
	defer home.Close()
	var subdir string
	for _, candidate := range []string{projectHome, "documents/Unsloth Studio"} {
		if parent == join(s.root, candidate) {
			subdir = candidate
			break
		}
	}
	if subdir == "" {
		return nil, errors.New("项目工作区不在本机应用管理的目录内")
	}
	if create {
		if e = home.MkdirAll(subdir, 0700); e != nil {
			return nil, e
		}
	}
	return openWorkspaceDir(home, subdir)
}

func (s *Service) newProjectRoot() (string, string, func(), error) {
	base, e := s.openProjectHome(join(s.root, projectHome), true)
	if e != nil {
		return "", "", nil, e
	}
	name := "project-" + randomID()[:16]
	if e = base.Mkdir(name, 0700); e != nil {
		base.Close()
		return "", "", nil, e
	}
	path := join(base.Name(), name)
	if e = base.Mkdir(join(name, "sandbox"), 0700); e != nil {
		base.RemoveAll(name)
		base.Close()
		return "", "", nil, e
	}
	dir, e := openWorkspaceDir(base, name)
	if e != nil {
		base.RemoveAll(name)
		base.Close()
		return "", "", nil, e
	}
	id, e := rootIdentity(dir)
	dir.Close()
	if e != nil {
		base.RemoveAll(name)
		base.Close()
		return "", "", nil, e
	}
	base.Close()
	return path, id, func() {
		if base, e := s.openProjectHome(filepath.Dir(path), false); e == nil {
			defer base.Close()
			if d, e := openWorkspaceDir(base, name); e == nil {
				got, e := rootIdentity(d)
				d.Close()
				if e == nil && got == id {
					base.RemoveAll(name)
				}
			}
		}
	}, nil
}

func (s *Service) openProjectRoot(p M) (*os.Root, error) {
	path := str(p, "rootPath")
	name := filepath.Base(path)
	if !workspaceBaseName(name) {
		return nil, os.ErrNotExist
	}
	home, e := s.openProjectHome(filepath.Dir(path), false)
	if e != nil {
		return nil, e
	}
	defer home.Close()
	dir, e := openWorkspaceDir(home, name)
	if e != nil {
		return nil, e
	}
	if id := str(p, "managedIdentity"); id != "" {
		got, err := rootIdentity(dir)
		if err != nil || got != id {
			dir.Close()
			return nil, projectConflict
		}
	}
	return dir, nil
}

func (s *Service) projectDir(p M) (*os.Root, error) {
	if d := str(p, "workingFolder"); d != "" {
		return openPickedFolder(d, str(p, "folderIdentity"))
	}
	root, e := s.openProjectRoot(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	return openWorkspaceDir(root, "sandbox")
}

// This is a read-only preview. Repository instructions never enable tools
// and are not automatically sent to a model.
func (s *Service) projectInstructions(id string) (M, error) {
	s.workspace.projects.RLock()
	defer s.workspace.projects.RUnlock()
	p, e := readProject(s.db, id)
	if e != nil {
		return nil, e
	}
	root, e := s.projectDir(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	file, e := openWorkspaceFile(root, "AGENTS.md")
	if errors.Is(e, os.ErrNotExist) {
		return M{"text": ""}, nil
	}
	if e != nil {
		return nil, e
	}
	defer file.Close()
	raw, e := io.ReadAll(io.LimitReader(file, (256<<10)+1))
	if e != nil {
		return nil, e
	}
	if len(raw) > 256<<10 || !utf8.Valid(raw) {
		return nil, errors.New("项目说明须为 256 KiB 以内的 UTF-8 文本")
	}
	return M{"text": string(raw)}, nil
}

// A compatible old row can predate root_path. Only a blank path gets a new
// workspace. A missing path on disk might belong to a disconnected volume.
func (s *Service) ensureProjectDir(p M) error {
	if str(p, "rootPath") != "" {
		return nil
	}
	path, id, remove, e := s.newProjectRoot()
	if e != nil {
		return e
	}
	tx, e := s.db.Begin()
	if e != nil {
		remove()
		return e
	}
	defer tx.Rollback()
	res, e := tx.Exec("UPDATE chat_projects SET root_path=? WHERE id=? AND coalesce(root_path,'')=''", path, p["id"])
	if e == nil {
		if n, _ := res.RowsAffected(); n != 1 {
			e = projectConflict
		}
	}
	if e == nil {
		_, e = tx.Exec("INSERT INTO bq_project_roots(project_id,identity) VALUES(?,?)", p["id"], id)
	}
	if e == nil {
		e = tx.Commit()
	}
	if e != nil {
		remove()
		return e
	}
	p["rootPath"], p["managedIdentity"] = path, id
	return nil
}

func projectSettings(p, m M) error {
	if _, ok := m["name"]; ok {
		p["name"] = strings.TrimSpace(str(m, "name"))
	}
	if str(p, "name") == "" || utf8.RuneCountInString(str(p, "name")) > 200 {
		return errors.New("请输入 1 至 200 字的项目名称")
	}
	if v, ok := m["instructions"]; ok {
		text, ok := v.(string)
		if !ok || len(text) > 1<<20 {
			return errors.New("项目指令无效或过长")
		}
		p["instructions"] = text
	}
	if mode, ok := m["memoryMode"]; ok {
		switch mode {
		case "off", "project_only", "default":
			p["memoryMode"] = mode
		default:
			return errors.New("无效的记忆范围")
		}
	}
	for _, key := range []string{"archived", "folderSkills", "sandboxWorkingFolder"} {
		if v, ok := m[key]; ok {
			b, ok := v.(bool)
			if !ok {
				return errors.New("项目开关必须是布尔值")
			}
			if key == "folderSkills" && b &&
				(str(p, "workingFolder") == "" || str(p, "workingFolder") != str(m, "folderSkillsFor")) {
				return projectConflict
			}
			p[key] = b
		}
	}
	if value, ok := m["mcpServerIds"]; ok {
		ids, array := value.([]any)
		if value != nil && (!array || len(ids) > 1000) {
			return errors.New("MCP 服务器列表无效")
		}
		for _, v := range ids {
			if id, ok := v.(string); !ok || strings.TrimSpace(id) == "" || len(id) > 256 {
				return errors.New("MCP 服务器 ID 无效")
			}
		}
		p["mcpServerIds"] = value
	}
	if value, ok := m["skillChoices"]; ok {
		changes, ok := value.(M)
		if !ok || len(changes) > 1000 {
			return errors.New("项目技能列表无效")
		}
		choices := obj(p["skillChoices"])
		for name, v := range changes {
			if name == "" || len(name) > 64 {
				return errors.New("项目技能名称无效")
			}
			if v == nil {
				delete(choices, name)
			} else if b, ok := v.(bool); ok {
				choices[name] = b
			} else {
				return errors.New("项目技能开关无效")
			}
		}
		p["skillChoices"] = choices
	}
	p["updatedAt"] = now()
	if updated := num(m, "updatedAt"); updated > 0 && updated <= 9007199254740991 {
		p["updatedAt"] = updated
	}
	return nil
}

func (s *Service) createProject(m M) (M, error) {
	id := str(m, "id")
	if id == "" {
		id = randomID()[:32]
	}
	if !projectIDPattern.MatchString(id) {
		return nil, errors.New("项目标识无效")
	}
	p := M{
		"id":           id,
		"memoryMode":   "default",
		"archived":     false,
		"instructions": "",
		"createdAt":    now(),
		"skillChoices": M{},
	}
	if created := num(m, "createdAt"); created > 0 && created <= 9007199254740991 {
		p["createdAt"] = created
	}
	if err := projectSettings(p, m); err != nil {
		return nil, err
	}
	var grant folderGrant
	if lease := str(m, "nativePathLease"); lease != "" {
		var e error
		grant, e = s.consumeFolder(lease)
		if e != nil {
			return nil, e
		}
		if name := strings.TrimSpace(filepath.Base(grant.path)); m["useFolderName"] == true && name != "" &&
			utf8.RuneCountInString(name) <= 200 {
			p["name"] = name
		}
		if m["reuseExisting"] == true {
			ps, e := rows(s.db, projectColumns+" WHERE p.working_folder=? AND p.archived=0 LIMIT 1", grant.path)
			if e != nil {
				return nil, e
			}
			if len(ps) > 0 {
				// Reopening an existing project must not reset folder skills
				// or permissions, nor silently trust a replaced directory.
				identity, err := grant.identity()
				if err != nil || identity != str(ps[0], "folderIdentity") {
					return nil, projectConflict
				}
				return ps[0], nil
			}
		}
	}
	if _, e := readProject(s.db, id); e == nil {
		return nil, os.ErrExist
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	root, identity, rollback, e := s.newProjectRoot()
	if e != nil {
		return nil, e
	}
	keep := false
	defer func() {
		if !keep {
			rollback()
		}
	}()
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	_, e = tx.Exec(
		`INSERT INTO chat_projects(id,name,instructions,mcp_server_ids,skill_choices,root_path,archived,memory_mode,created_at,updated_at)
VALUES(?,?,?,?,?,?,?,?,?,?)`,
		id,
		p["name"],
		p["instructions"],
		encode(p["mcpServerIds"]),
		encode(p["skillChoices"]),
		root,
		p["archived"],
		p["memoryMode"],
		p["createdAt"],
		p["updatedAt"],
	)
	if e != nil {
		return nil, e
	}
	if _, e = tx.Exec("INSERT INTO bq_project_roots(project_id,identity) VALUES(?,?)", id, identity); e != nil {
		return nil, e
	}
	if e = placeProject(tx, id, m); e != nil {
		return nil, e
	}
	if grant.path != "" {
		if e = putProjectFolder(tx, id, grant); e != nil {
			return nil, e
		}
	}
	if !s.owner() {
		return nil, noAccess
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	keep = true
	return readProject(s.db, id)
}

func (s *Service) updateProject(id string, m M) (M, error) {
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	p, e := readProject(tx, id)
	if e != nil {
		return nil, e
	}
	p["folderSkills"] = num(p, "folderSkills") != 0
	p["sandboxWorkingFolder"] = num(p, "sandboxWorkingFolder") != 0
	if e = projectSettings(p, m); e != nil {
		return nil, e
	}
	_, e = tx.Exec(
		`UPDATE chat_projects SET name=?,instructions=?,mcp_server_ids=?,skill_choices=?,folder_skills=?,sandbox_working_folder=?,archived=?,memory_mode=?,updated_at=? WHERE id=?`,
		p["name"],
		p["instructions"],
		encode(p["mcpServerIds"]),
		encode(p["skillChoices"]),
		p["folderSkills"],
		p["sandboxWorkingFolder"],
		p["archived"],
		p["memoryMode"],
		p["updatedAt"],
		id,
	)
	if e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke("projects/" + id)
	s.clearProjectContexts(id)
	return readProject(s.db, id)
}

func putProjectFolder(tx *sql.Tx, id string, g folderGrant) error {
	var path, identity any
	if g.path != "" {
		id, e := g.identity()
		if e != nil {
			return e
		}
		path, identity = g.path, id
	}
	_, e := tx.Exec(
		`UPDATE chat_projects SET working_folder=?,working_folder_identity=?,working_folder_stable_identity=NULL,folder_skills=0,sandbox_working_folder=0,updated_at=? WHERE id=?`,
		path,
		identity,
		now(),
		id,
	)
	return e
}

func (s *Service) attachProject(p M, g folderGrant) (M, error) {
	if p["archived"] == true && g.path != "" {
		return nil, errors.New("请先恢复该项目")
	}
	if num(p, "worktree") == 1 {
		return nil, errors.New("请先在版本控制页移除工作树")
	}
	id := str(p, "id")
	tx, e := s.db.Begin()
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	if e = putProjectFolder(tx, id, g); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke("projects/" + id)
	s.clearProjectContexts(id)
	return readProject(s.db, id)
}

func (s *Service) projectReplies(id string) []string {
	s.mu.Lock()
	active := map[string]bool{}
	for rid := range s.active {
		if run := s.runs[rid]; run != nil {
			active[run.thread] = true
		}
	}
	s.mu.Unlock()
	out := []string{}
	if len(active) > 0 {
		ts, _ := rows(s.db, "SELECT id FROM chat_threads WHERE project_id=?", id)
		for _, t := range ts {
			if tid := str(t, "id"); active[tid] {
				out = append(out, tid)
			}
		}
	}
	return out
}

// Only remove a managed, identity-checked project root. The linked work
// folder is never the deletion target. Stage deletion before committing so a
// database failure leaves the original directory in place.
func (s *Service) deleteProject(p M, remove bool) (M, error) {
	id := str(p, "id")
	if len(s.projectReplies(id)) != 0 {
		return nil, errors.New("请先停止项目中的对话生成")
	}
	var base *os.Root
	var name, tmp string
	if remove && str(p, "rootPath") != "" {
		if num(p, "worktree") == 1 {
			return nil, errors.New("请先在版本控制页移除工作树")
		}
		if str(p, "managedIdentity") == "" {
			return nil, errors.New("旧项目工作区无法确认归属，请取消勾选删除文件并手动管理原目录")
		}
		dir, e := s.openProjectRoot(p)
		if e != nil {
			return nil, e
		}
		dir.Close()
		path := str(p, "rootPath")
		if sandbox, e := filepath.EvalSymlinks(join(path, "sandbox")); e == nil {
			var used bool
			if e = s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM bq_git_worktrees WHERE main_dir=?)", sandbox).Scan(&used); e != nil {
				return nil, e
			}
			if used {
				return nil, errors.New("此项目仍有工作树，请先移除相关工作树或选择保留文件")
			}
		}
		base, e = s.openProjectHome(filepath.Dir(path), false)
		if e != nil {
			return nil, e
		}
		defer base.Close()
		name, tmp = filepath.Base(path), ".deleting-"+randomID()
		if e = base.Rename(name, tmp); e != nil {
			return nil, e
		}
		current, e := openWorkspaceDir(base, tmp)
		if e == nil {
			var got string
			got, e = rootIdentity(current)
			current.Close()
			if e == nil && got != str(p, "managedIdentity") {
				e = projectConflict
			}
		}
		if e != nil {
			base.Rename(tmp, name)
			return nil, e
		}
	}
	res, e := s.db.Exec("DELETE FROM chat_projects WHERE id=? AND root_path IS ?", id, p["rootPath"])
	if e == nil {
		if n, _ := res.RowsAffected(); n != 1 {
			e = projectConflict
		}
	}
	if e != nil {
		if base != nil {
			base.Rename(tmp, name)
		}
		return nil, e
	}
	s.revoke("projects/" + id)
	s.clearProjectContexts(id)
	if base != nil {
		if e = base.RemoveAll(tmp); e != nil {
			p["cleanupError"] = "记录已删除，部分工作区文件未能清理：" + join(base.Name(), tmp)
		}
	}
	return p, nil
}

func (s *Service) projectsHTTP(w http.ResponseWriter, r *http.Request, path string, m M) (any, error) {
	id, action, _ := strings.Cut(path, "/")
	if id == "" && r.Method == "GET" {
		items, err := rows(
			s.db,
			projectColumns+" WHERE (? OR p.archived=0) ORDER BY p.updated_at DESC,p.id",
			r.URL.Query().Get("include_archived") == "true",
		)
		for _, p := range items {
			publicProject(p)
		}
		if err != nil {
			return nil, err
		}
		groups, e := listGroups(s.db)
		return M{"projects": items, "folders": groups}, e
	}
	s.workspace.projects.Lock()
	defer s.workspace.projects.Unlock()
	if !s.owner() {
		return nil, noAccess
	}
	var p M
	var e error
	if id == "" && r.Method == "POST" {
		p, e = s.createProject(m)
	} else {
		if p, e = readProject(s.db, id); e != nil {
			return nil, e
		}
		switch {
		case action == "placement" && r.Method == "PUT":
			return s.projectPlacement(id, m)
		case action == "" && r.Method == "GET":
			if r.URL.Query().Get("require_workspace") != "false" {
				e = s.ensureProjectDir(p)
			}
		case action == "" && r.Method == "PATCH":
			p, e = s.updateProject(id, m)
		case action == "" && r.Method == "DELETE":
			p, e = s.deleteProject(p, r.URL.Query().Get("delete_files") == "true")
		case action == "memory" || action == "context" || strings.HasPrefix(action, "context/"):
			return s.projectContextHTTP(r, p, action, m)
		case action == "working-folder" && (r.Method == "PUT" || r.Method == "DELETE"):
			var grant folderGrant
			if r.Method == "PUT" {
				if m["serverPath"] != nil {
					return nil, errors.New("请通过桌面选择器关联本机目录")
				}
				grant, e = s.consumeFolder(str(m, "nativePathLease"))
				if e != nil {
					return nil, e
				}
			}
			p, e = s.attachProject(p, grant)
		case strings.HasPrefix(action, "documents/") && (r.Method == "GET" || r.Method == "HEAD"):
			return s.projectDocument(w, r, id, strings.TrimPrefix(action, "documents/"))
		default:
			if e = s.ensureProjectDir(p); e != nil {
				return nil, e
			}
			if strings.HasPrefix(action, "files") {
				return s.projectFiles(w, r, p, action, m)
			}
			return s.projectGit(w, r, p, action, m)
		}
	}
	if e != nil {
		return nil, e
	}
	return publicProject(p), nil
}
