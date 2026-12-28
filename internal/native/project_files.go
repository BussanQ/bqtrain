package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

func workspaceBaseName(name string) bool {
	if name == "." || len(name) > 255 || !filepath.IsLocal(name) || !fs.ValidPath(name) ||
		strings.ContainsAny(name, "/\\:") ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	// Some local volumes ignore suffixes or format characters in filenames.
	canonical := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	canonical = strings.TrimRight(canonical, ". ")
	return canonical != "" && !strings.EqualFold(canonical, ".git")
}

func openWorkspaceDir(root *os.Root, path string) (*os.Root, error) {
	path = filepath.ToSlash(path)
	if path == "." || path == "" {
		return root.OpenRoot(".")
	}
	dir := root
	for _, part := range strings.Split(path, "/") {
		if !workspaceBaseName(part) {
			if dir != root {
				dir.Close()
			}
			return nil, os.ErrPermission
		}
		info, err := dir.Lstat(part)
		if err != nil || !info.IsDir() {
			if dir != root {
				dir.Close()
			}
			return nil, os.ErrNotExist
		}
		next, err := dir.OpenRoot(part)
		if dir != root {
			dir.Close()
		}
		if err != nil {
			return nil, err
		}
		got, err := next.Stat(".")
		if err != nil || !os.SameFile(info, got) {
			next.Close()
			return nil, projectConflict
		}
		dir = next
	}
	return dir, nil
}

// Resolve each parent by handle. os.Root alone permits symlinks that remain
// beneath it; a linked folder should not expose a hidden target by alias.
func workspaceParent(root *os.Root, path string) (*os.Root, string, error) {
	path = filepath.ToSlash(path)
	if !fs.ValidPath(path) || len(path) > 4096 {
		return nil, "", os.ErrPermission
	}
	base := filepath.Base(path)
	if !workspaceBaseName(base) {
		return nil, "", os.ErrPermission
	}
	dir, e := openWorkspaceDir(root, filepath.Dir(path))
	return dir, base, e
}

func openWorkspaceFile(root *os.Root, path string) (*os.File, error) {
	dir, name, e := workspaceParent(root, path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	before, e := dir.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !before.Mode().IsRegular() {
		return nil, os.ErrPermission
	}
	f, e := dir.OpenFile(name, os.O_RDONLY|workspaceReadFlag, 0)
	if e != nil {
		return nil, e
	}
	after, e := f.Stat()
	if e != nil || !os.SameFile(before, after) || !after.Mode().IsRegular() || !privatePartialHandle(f) {
		f.Close()
		return nil, os.ErrPermission
	}
	return f, nil
}

func workspaceFingerprint(info os.FileInfo) string {
	return fmt.Sprintf("%s-%x-%x", workspaceFileID(info), info.ModTime().UnixNano(), info.Size())
}

func workspaceType(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".jsonl", ".md", ".yaml", ".yml", ".toml", ".py", ".log", ".go", ".rs", ".ts", ".vue", ".sql", ".sh":
		return "text/plain"
	case ".wav":
		return "audio/wav"
	case ".ogg":
		return "audio/ogg"
	case ".gguf", ".safetensors":
		return "application/octet-stream"
	}
	if t, _, e := mime.ParseMediaType(mime.TypeByExtension(ext)); e == nil {
		return t
	}
	return "application/octet-stream"
}

func serveWorkspaceFile(
	w http.ResponseWriter,
	r *http.Request,
	f io.ReadSeeker,
	name, contentType string,
	inline bool,
) (any, error) {
	// Never render a document with active content in the gateway's origin.
	switch contentType {
	case "image/png", "image/gif", "image/jpeg", "image/bmp", "image/webp", "image/avif",
		"audio/mpeg", "audio/wav", "audio/x-wav", "audio/webm", "audio/ogg", "audio/aac", "audio/mp4", "audio/flac",
		"video/mp4", "video/webm", "video/quicktime", "video/ogg":
	default:
		inline = false
	}
	if !inline {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
		contentType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, f)
	return nil, sent
}

func writeWorkspaceFile(dir *os.Root, name string, src io.Reader, limit int64, expected string) (int64, error) {
	if !workspaceBaseName(name) {
		return 0, os.ErrPermission
	}
	mode := os.FileMode(0600)
	if expected != "" {
		previous, err := dir.Lstat(name)
		if err != nil || !previous.Mode().IsRegular() || workspaceFingerprint(previous) != expected {
			return 0, projectConflict
		}
		mode = previous.Mode().Perm()
	}
	tmp := ".bqtrain-" + randomID() + ".tmp"
	dst, e := dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return 0, e
	}
	token, e := dst.Stat()
	if e != nil {
		dst.Close()
		return 0, e
	}
	defer func() {
		if info, e := dir.Lstat(tmp); e == nil && os.SameFile(info, token) {
			dir.Remove(tmp)
		}
	}()
	if limit > 0 {
		src = io.LimitReader(src, limit+1)
	}
	n, e := io.Copy(dst, src)
	if e == nil && limit > 0 && n > limit {
		e = errors.New("文件过大，请缩小文件后重试")
	}
	if e == nil && mode != 0600 {
		e = dst.Chmod(mode)
	}
	if e == nil {
		e = dst.Sync()
	}
	if closeErr := dst.Close(); e == nil {
		e = closeErr
	}
	if e != nil {
		return 0, e
	}
	if info, err := dir.Lstat(tmp); err != nil || !os.SameFile(info, token) {
		return 0, projectConflict
	}
	if expected == "" {
		// No-clobber publication. A concurrent user edit wins the race.
		e = dir.Link(tmp, name)
	} else {
		info, err := dir.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || workspaceFingerprint(info) != expected {
			return 0, projectConflict
		}
		e = dir.Rename(tmp, name)
	}
	return n, e
}

func (s *Service) copyToProject(projectID, folder, name string, src io.Reader) (M, error) {
	s.workspace.projects.Lock()
	defer s.workspace.projects.Unlock()
	if !s.owner() {
		return nil, noAccess
	}
	switch folder {
	case "files", "images", "videos", "audio":
	default:
		return nil, os.ErrPermission
	}
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return nil, os.ErrPermission
	}
	p, e := readProject(s.db, projectID)
	if e != nil {
		return nil, e
	}
	if p["archived"] == true {
		return nil, errors.New("请先恢复该项目")
	}
	if e = s.ensureProjectDir(p); e != nil {
		return nil, e
	}
	root, e := s.projectDir(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if e = root.Mkdir(folder, 0700); e != nil && !errors.Is(e, os.ErrExist) {
		return nil, e
	}
	dir, e := openWorkspaceDir(root, folder)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	result := M{"path": join(dir.Name(), name), "already": false}
	if info, err := dir.Lstat(name); err == nil && info.Mode().IsRegular() {
		result["already"] = true
		return result, nil
	}
	if _, e = writeWorkspaceFile(dir, name, src, 0, ""); e != nil {
		return nil, e
	}
	return result, nil
}

func projectVisible(name string, showHidden bool) bool {
	if !workspaceBaseName(name) || name == ".unsloth_sandbox" || strings.HasPrefix(name, ".bqtrain-") {
		return false
	}
	return showHidden || !strings.HasPrefix(name, ".")
}

func listProjectFiles(root *os.Root, path string, hidden bool, chosen bool) (M, error) {
	dir, e := openWorkspaceDir(root, path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	f, e := dir.Open(".")
	if e != nil {
		return nil, e
	}
	defer f.Close()
	entries := []M{}
	truncated := false
	for !truncated {
		page, e := f.ReadDir(256)
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		for _, d := range page {
			if !projectVisible(d.Name(), hidden) {
				continue
			}
			stat, e := d.Info()
			if e != nil || !(stat.IsDir() || stat.Mode().IsRegular()) {
				continue
			}
			if len(entries) >= 2000 {
				truncated = true
				break
			}
			v := M{
				"name":        d.Name(),
				"hidden":      strings.HasPrefix(d.Name(), "."),
				"kind":        "dir",
				"fingerprint": workspaceFingerprint(stat),
			}
			if !stat.IsDir() {
				v["kind"] = "file"
				v["size"] = stat.Size()
			}
			entries = append(entries, v)
		}
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i]["kind"] != entries[j]["kind"] {
			return entries[i]["kind"] == "dir"
		}
		return strings.ToLower(str(entries[i], "name")) < strings.ToLower(str(entries[j], "name"))
	})
	return M{"root": root.Name(), "path": path, "chosen": chosen, "entries": entries, "truncated": truncated}, nil
}

func searchProjectFiles(ctx context.Context, root *os.Root, q string, limit int, hidden bool) (M, error) {
	q = strings.ToLower(strings.TrimSpace(q))
	if len(q) > 512 {
		return nil, errors.New("查找内容过长")
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 500)
	hits := []M{}
	count := 0
	truncated := false
	e := fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == "." {
			return e
		}
		if e != nil {
			return nil
		}
		count++
		if count > 50000 {
			truncated = true
			return fs.SkipAll
		}
		if !projectVisible(d.Name(), hidden) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() || !strings.Contains(strings.ToLower(path), q) {
			return nil
		}
		info, e := d.Info()
		if e == nil && info.Mode().IsRegular() {
			hits = append(
				hits,
				M{"path": path, "name": d.Name(), "size": info.Size(), "fingerprint": workspaceFingerprint(info)},
			)
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := strings.ToLower(str(hits[i], "name")), strings.ToLower(str(hits[j], "name"))
		if (a == q) != (b == q) {
			return a == q
		}
		if strings.Contains(a, q) != strings.Contains(b, q) {
			return strings.Contains(a, q)
		}
		return len(str(hits[i], "path")) < len(str(hits[j], "path"))
	})
	return M{"results": hits[:min(len(hits), limit)], "truncated": truncated || len(hits) > limit}, nil
}

func projectUpload(r *http.Request, root *os.Root, path string) (any, error) {
	dir, e := openWorkspaceDir(root, path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	mr, e := r.MultipartReader()
	if e != nil {
		return nil, e
	}
	part, e := mr.NextPart()
	if e != nil {
		return nil, e
	}
	if part.FormName() != "file" || !projectVisible(part.FileName(), true) {
		return nil, errors.New("请选择一个文件")
	}
	if _, e = writeWorkspaceFile(dir, part.FileName(), part, 512<<20, ""); e != nil {
		return nil, e
	}
	return M{"name": part.FileName()}, nil
}

func (s *Service) projectFiles(w http.ResponseWriter, r *http.Request, p M, action string, m M) (any, error) {
	root, e := s.projectDir(p)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	return workspaceFiles(w, r, p, root, action, m)
}
func workspaceFiles(w http.ResponseWriter, r *http.Request, p M, root *os.Root, action string, m M) (any, error) {
	q := r.URL.Query()
	path := q.Get("path")
	if path == "" {
		path = str(m, "path")
	}
	if path != "" {
		for _, part := range strings.Split(filepath.ToSlash(path), "/") {
			if !projectVisible(part, true) {
				return nil, os.ErrPermission
			}
		}
	}
	hidden := q.Get("show_hidden") == "true"
	switch r.Method + " " + action {
	case "GET files":
		return listProjectFiles(root, path, hidden, str(p, "workingFolder") != "")
	case "GET files/search":
		limit, _ := strconv.Atoi(q.Get("limit"))
		return searchProjectFiles(r.Context(), root, q.Get("q"), limit, hidden)
	case "GET files/content", "HEAD files/content":
		f, e := openWorkspaceFile(root, path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		return serveWorkspaceFile(w, r, f, filepath.Base(path), workspaceType(path), true)
	}
	if p["archived"] == true {
		return nil, errors.New("请先恢复该项目")
	}
	if action == "files/upload" && r.Method == "POST" {
		return projectUpload(r, root, path)
	}
	dir, name, e := workspaceParent(root, path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	if !projectVisible(name, true) {
		return nil, os.ErrPermission
	}
	switch r.Method + " " + action {
	case "POST files":
		if m["kind"] != "dir" {
			return nil, errors.New("请选择新建文件夹")
		}
		e = dir.Mkdir(name, 0700)
	case "PUT files/content":
		text, ok := m["text"].(string)
		if !ok || !utf8.ValidString(text) || strings.IndexByte(text, 0) >= 0 {
			return nil, errors.New("只能保存 UTF-8 文本")
		}
		version := str(m, "fingerprint")
		if version == "" && m["create"] != true {
			return nil, projectConflict
		}
		if version != "" {
			f, err := openWorkspaceFile(dir, name)
			if err != nil {
				return nil, err
			}
			f.Close()
		}
		_, e = writeWorkspaceFile(dir, name, strings.NewReader(text), 2_000_000, version)
	case "DELETE files":
		info, err := dir.Lstat(name)
		if err != nil || !(info.Mode().IsRegular() || info.IsDir()) ||
			workspaceFingerprint(info) != q.Get("fingerprint") {
			return nil, projectConflict
		}
		e = dir.Remove(name)
	default:
		return nil, errors.New("无效的文件请求")
	}
	return M{"ok": e == nil}, e
}
