package native

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/text/unicode/norm"
)

// A chat's scratch directory is separate from its project workspace. Only
// stage a directory we can identify exactly, under the pinned sandbox root.
// Staging is reversible until the SQLite transaction successfully commits.
type scratchCleanup struct {
	root     *os.Root
	files    map[string]string
	locks    []*sync.Mutex
	projects *sync.RWMutex
}

func (p *scratchCleanup) finish(committed bool) int {
	if p == nil {
		return 0
	}
	failed := 0
	for id, tomb := range p.files {
		var e error
		if committed {
			e = p.root.RemoveAll(tomb)
		} else if _, stat := p.root.Lstat(id); os.IsNotExist(stat) {
			e = p.root.Rename(tomb, id)
		} else {
			e = os.ErrExist
		}
		if e != nil {
			failed++
		}
	}
	if p.root != nil {
		p.root.Close()
	}
	for _, lock := range p.locks {
		lock.Unlock()
	}
	if p.projects != nil {
		p.projects.RUnlock()
	}
	return failed
}

// Index protected paths once. Only the first component below the sandbox
// matters, including a project or indexed source nested inside a chat. Keep
// both logical and physical spellings (including symlinked /var on macOS).
func foldedPath(path string) string { return norm.NFC.String(strings.ToLower(filepath.Clean(path))) }
func resolvedFolder(path string) string {
	// A leaf may be temporarily missing. Resolve the nearest existing parent
	// so its symlink does not hide a protected subdirectory.
	prefix, tail := filepath.Clean(path), ""
	for {
		if actual, e := filepath.EvalSymlinks(prefix); e == nil {
			return foldedPath(join(actual, tail))
		}
		if prefix == filepath.Dir(prefix) {
			return foldedPath(path)
		}
		tail = join(filepath.Base(prefix), tail)
		prefix = filepath.Dir(prefix)
	}
}
func protectedSandbox(ctx context.Context, tx *sql.Tx, root string, targets []string) (map[string]bool, error) {
	folders, e := rows(tx, `SELECT working_folder AS path FROM chat_projects WHERE working_folder IS NOT NULL
 UNION SELECT root_path FROM chat_projects WHERE root_path IS NOT NULL
 UNION SELECT main_dir FROM bq_git_worktrees
 UNION SELECT git_dir FROM bq_git_worktrees
 UNION SELECT path FROM bq_project_links
 UNION SELECT path FROM bq_book_links
 UNION SELECT path FROM scan_folders
 UNION SELECT CASE WHEN p.type='object' THEN json_extract(p.value,'$.path') ELSE p.value END
 FROM app_settings AS a,json_each(a.value_json) AS p WHERE a.key='library.locations'`)
	if e != nil {
		return nil, e
	}
	protected := map[string]bool{}
	roots := []string{foldedPath(root), resolvedFolder(root)}
	for _, row := range folders {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		path := str(row, "path")
		if !filepath.IsAbs(path) {
			continue
		}
		for _, p := range []string{foldedPath(path), resolvedFolder(path)} {
			for _, dir := range roots {
				if rel, e := filepath.Rel(p, dir); e == nil && filepath.IsLocal(rel) {
					protected[""] = true
					return protected, nil
				}
				if rel, e := filepath.Rel(dir, p); e == nil && filepath.IsLocal(rel) {
					component, _, _ := strings.Cut(rel, string(filepath.Separator))
					protected[component] = true
				}
			}
		}
	}
	chosen := map[string]string{}
	for _, id := range targets {
		key := foldedPath(id)
		if other := chosen[key]; other != "" && other != id {
			protected[key] = true
		}
		chosen[key] = id
	}
	// A second thread with different casing or Unicode normalization can
	// refer to the same directory on a case-insensitive file system.
	ids, e := tx.QueryContext(ctx, "SELECT id FROM chat_threads")
	if e != nil {
		return nil, e
	}
	defer ids.Close()
	for ids.Next() {
		var id string
		if e = ids.Scan(&id); e != nil {
			return nil, e
		}
		key := foldedPath(id)
		if expected, ok := chosen[key]; ok && expected != id {
			protected[key] = true
		}
	}
	return protected, ids.Err()
}

func (s *Service) stageChatFiles(ctx context.Context, tx *sql.Tx, targets []string) (*scratchCleanup, error) {
	if s.member != nil || ctx.Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	busy := errors.New("对话文件仍在使用，请等待当前任务完成")
	if !s.workspace.projects.TryRLock() {
		return nil, busy
	}
	p := &scratchCleanup{files: map[string]string{}, projects: &s.workspace.projects}
	ready := false
	defer func() {
		if !ready {
			p.finish(false)
		}
	}()
	locked := [32]bool{}
	for _, id := range targets {
		if !workspaceBaseName(id) || strings.HasPrefix(strings.ToLower(id), "project-") || strings.HasPrefix(id, ".") ||
			strings.TrimRight(id, ". ") != id {
			return nil, errors.New("存在无法安全定位的会话目录，请选择仅删除对话")
		}
		n := sha256.Sum256([]byte(id))[0] % 32
		if locked[n] {
			continue
		}
		lock := &s.workspace.scratch[n]
		if !lock.TryLock() {
			return nil, busy
		}
		locked[n] = true
		p.locks = append(p.locks, lock)
	}
	var running bool
	err := tx.QueryRowContext(ctx, `WITH selected AS (SELECT value FROM json_each(?))
 SELECT EXISTS(SELECT 1 FROM chat_messages WHERE thread_id IN selected AND json_valid(metadata_json) AND json_extract(metadata_json,'$.generationSettled')=0)
 OR EXISTS(SELECT 1 FROM bq_prompt_queue WHERE thread IN selected AND json_array_length(items)>0)`, encode(targets)).Scan(&running)
	if err != nil {
		return nil, err
	}
	if running {
		return nil, busy
	}
	parent, e := s.openDataFolder(workspaceDir, false)
	if e != nil {
		return nil, e
	}
	defer parent.Close()
	entry, e := parent.Lstat("sandbox")
	if os.IsNotExist(e) {
		ready = true
		return p, nil
	}
	if e != nil || !entry.IsDir() {
		return nil, noAccess
	}
	p.root, e = openWorkspaceDir(parent, "sandbox")
	if e != nil {
		return nil, e
	}
	protected, e := protectedSandbox(ctx, tx, p.root.Name(), targets)
	if e != nil {
		return nil, e
	}
	// Reject case aliases even if the current filesystem happens to ignore case.
	entries, e := p.root.Open(".")
	if e != nil {
		return nil, e
	}
	names, e := entries.Readdirnames(-1)
	entries.Close()
	if e != nil {
		return nil, e
	}
	known := map[string]bool{}
	for _, name := range names {
		known[name] = true
	}
	for _, id := range targets {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info, e := p.root.Lstat(id)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !known[id] || !info.IsDir() {
			return nil, errors.New("会话目录与本机文件不匹配，请选择仅删除对话")
		}
		if protected[""] || protected[foldedPath(id)] {
			return nil, errors.New("此目录与其他对话、项目或已关联资源重叠，请选择仅删除对话")
		}
		tomb := ".removed-" + randomID()
		if e = p.root.Rename(id, tomb); e != nil {
			return nil, e
		}
		p.files[id] = tomb
		moved, e := p.root.Lstat(tomb)
		if e != nil || !os.SameFile(info, moved) || !moved.IsDir() {
			return nil, noAccess
		}
	}
	ready = true
	return p, nil
}
