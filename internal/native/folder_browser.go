package native

import (
	"cmp"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const folderHistoryKey = "bq_recent_folders"
const folderLimit = 512

type folderEntry struct {
	Name      string `json:"name"`
	Hidden    bool   `json:"hidden"`
	HasModels bool   `json:"has_models"`
}

func browsePath(path string) (string, error) {
	home, _ := os.UserHomeDir()
	if path == "" || path == "~" {
		path = home
	} else if strings.HasPrefix(path, "~/") || runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`) {
		path = join(home, path[2:])
	}
	if !filepath.IsAbs(path) || len(path) > 8192 || !utf8.ValidString(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", errors.New("请输入完整的文件夹路径")
	}
	path = filepath.Clean(path)
	stat, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !stat.IsDir() || stat.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("请选择目录本身，不能选择文件或符号链接")
	}
	return path, nil
}

func browseModel(name string) bool { return gguf(name) || modelWeightExt(name) != "" }

func folderHasModels(dir *os.Root, name string, showHidden bool) bool {
	f, err := dir.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	entries, _ := f.ReadDir(64)
	for _, item := range entries {
		if item.Type().IsRegular() && browseModel(item.Name()) && (showHidden || !strings.HasPrefix(item.Name(), ".")) {
			return true
		}
	}
	return false
}

func folderEntries(
	ctx context.Context,
	root *os.Root,
	path string,
	hidden, hints bool,
) ([]folderEntry, int, bool, error) {
	dir, err := root.Open(".")
	if err != nil {
		return nil, 0, false, err
	}
	defer dir.Close()
	items, n := []folderEntry{}, 0
	truncated := false
	for i := 0; i < 64; i++ {
		if ctx.Err() != nil {
			return nil, 0, false, ctx.Err()
		}
		entries, e := dir.ReadDir(256)
		if e != nil && e != io.EOF {
			return nil, 0, false, e
		}
		for _, v := range entries {
			name := v.Name()
			if v.Type()&os.ModeSymlink != 0 || !utf8.ValidString(name) {
				continue
			}
			hide := strings.HasPrefix(name, ".") || hiddenFolderEntry(join(path, name))
			if hide && !hidden {
				continue
			}
			if v.IsDir() {
				items = append(items, folderEntry{Name: name, Hidden: hide})
			} else if v.Type().IsRegular() && browseModel(name) {
				n++
			}
		}
		if e == io.EOF || len(entries) < 256 {
			break
		}
		if i == 63 {
			truncated = true
		}
	}
	slices.SortFunc(items, func(a, b folderEntry) int {
		if n := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); n != 0 {
			return n
		}
		return cmp.Compare(a.Name, b.Name)
	})
	if len(items) > folderLimit {
		items = items[:folderLimit]
		truncated = true
	}
	// Hints are deliberately shallow. Never traverse the directory tree here.
	if hints && path != filepath.Dir(path) {
		end := time.Now().Add(450 * time.Millisecond)
		for i := range min(len(items), 128) {
			if ctx.Err() != nil {
				return nil, 0, false, ctx.Err()
			}
			if time.Now().After(end) {
				break
			}
			items[i].HasModels = folderHasModels(root, items[i].Name, hidden)
		}
	}
	return items, n, truncated, nil
}

func (s *Service) folderPlaces() []M {
	places := []M{}
	seen := map[string]bool{}
	add := func(path, label, kind string) {
		if !filepath.IsAbs(path) || seen[path] {
			return
		}
		seen[path] = true
		places = append(places, M{"path": path, "label": label, "kind": kind})
	}
	home, _ := os.UserHomeDir()
	add(home, "主目录", "home")
	for _, root := range folderVolumes() {
		add(root, root, "volume")
	}
	add(s.root, "工作目录", "workspace")
	if d := s.cache(); filepath.IsAbs(d) {
		if st, e := os.Stat(d); e == nil && st.IsDir() {
			add(d, "模型缓存", "cache")
		}
	}
	for _, v := range list(s.get(folderHistoryKey, nil)) {
		dir, _ := v.(string)
		add(dir, filepath.Base(dir), "recent")
	}
	return places
}

func (s *Service) rememberFolder(path string) error {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	recent := []string{}
	if path != "" {
		recent = append(recent, path)
		for _, v := range list(s.get(folderHistoryKey, nil)) {
			d, _ := v.(string)
			if d != path && filepath.IsAbs(d) {
				recent = append(recent, d)
			}
			if len(recent) >= 6 {
				break
			}
		}
	}
	return s.set(folderHistoryKey, recent)
}

func (s *Service) browseFolders(r *http.Request, m M) (M, error) {
	if s.member != nil || !s.owner() || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	q := r.URL.Query()
	path := q.Get("path")
	switch r.Method {
	case "POST":
		if m["action"] == "clear" {
			return M{"ok": true}, s.rememberFolder("")
		}
		if m["action"] == "select" {
			dir, e := browsePath(str(m, "path"))
			if e != nil {
				return nil, e
			}
			return M{"path": dir}, s.rememberFolder(dir)
		}
		if m["action"] != nil && m["action"] != "create" {
			return nil, pass
		}
		if !filepath.IsAbs(str(m, "parent")) {
			return nil, errors.New("请选择新目录的位置")
		}
		parent, e := browsePath(str(m, "parent"))
		if e != nil {
			return nil, e
		}
		name := str(m, "name")
		if name == "." || name != strings.TrimSpace(name) || len(name) > 255 || !filepath.IsLocal(name) ||
			filepath.Base(name) != name ||
			strings.ContainsAny(name, "/\\:\x00\r\n") ||
			strings.HasSuffix(name, ".") {
			return nil, errors.New("无效目录名")
		}
		root, e := os.OpenRoot(parent)
		if e != nil {
			return nil, e
		}
		defer root.Close()
		if e = root.Mkdir(name, 0700); e != nil {
			return nil, e
		}
		path = join(parent, name)
	case "GET":
	default:
		return nil, pass
	}
	dir, e := browsePath(path)
	if e != nil {
		return nil, e
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	entries, count, truncated, e := folderEntries(
		r.Context(),
		root,
		dir,
		q.Get("show_hidden") == "true",
		q.Get("model_hints") == "true",
	)
	if e != nil {
		return nil, e
	}
	parent := filepath.Dir(dir)
	if parent == dir {
		parent = ""
	}
	return M{
		"current":          dir,
		"parent":           parent,
		"places":           s.folderPlaces(),
		"entries":          entries,
		"model_files_here": count,
		"truncated":        truncated,
		"limit":            folderLimit,
		"separator":        string(filepath.Separator),
	}, nil
}
