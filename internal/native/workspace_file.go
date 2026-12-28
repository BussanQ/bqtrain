package native

import (
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// WithWorkspaceFile authorizes one existing file for a native desktop action.
// Never expose the result as a path-accepting HTTP or desktop endpoint.
func (s *Service) WithWorkspaceFile(thread, project, name string, action func(string, os.FileInfo) error) error {
	if !s.owner() || s.member != nil || (thread == "") == (project == "") || name == "" || len(name) > 4096 {
		return noAccess
	}
	for _, part := range strings.Split(filepath.ToSlash(name), "/") {
		if !projectVisible(part, true) {
			return noAccess
		}
	}
	var root *os.Root
	var err error
	if project != "" {
		s.workspace.projects.RLock()
		defer s.workspace.projects.RUnlock()
		p, e := readProject(s.db, project)
		if e != nil {
			return e
		}
		root, err = s.projectDir(p)
	} else {
		if !workspaceBaseName(thread) {
			return noAccess
		}
		lock := &s.workspace.scratch[sha256.Sum256([]byte(thread))[0]%32]
		if !lock.TryLock() {
			return errors.New("文件仍在使用，请稍后重试")
		}
		defer lock.Unlock()
		if !scopeExists(s.db, "threads/"+thread) {
			return noAccess
		}
		root, err = s.openDataFolder(join(workspaceDir, "sandbox", thread), false)
	}
	if err != nil {
		return err
	}
	defer root.Close()
	f, e := openWorkspaceFile(root, name)
	if e != nil {
		return e
	}
	defer f.Close()
	target := filepath.Join(root.Name(), name)
	info, e := f.Stat()
	if e != nil {
		return e
	}
	actual, e := os.Lstat(target)
	if e != nil || !filepath.IsAbs(target) || !actual.Mode().IsRegular() || !os.SameFile(info, actual) || !s.owner() {
		return projectConflict
	}
	return action(target, info)
}
