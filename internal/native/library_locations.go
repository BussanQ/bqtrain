package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/shirou/gopsutil/v4/disk"
)

var libraryKeys = []string{"uploads", "images", "videos", "audio", "fineTunes", "exports"}
var libraryDefault = map[string]string{"uploads": "library", "images": "images", "videos": "videos", "audio": "audio", "fineTunes": "outputs", "exports": "exports"}
var librarySubdir = map[string]string{"uploads": "BQTrain Library", "images": "BQTrain Images", "videos": "BQTrain Videos", "audio": "BQTrain Audio"}

func (s *Service) librarySettings() (M, error) {
	var raw string
	e := s.db.QueryRow("SELECT value_json FROM app_settings WHERE key='library.locations'").Scan(&raw)
	if e == sql.ErrNoRows {
		return M{}, nil
	}
	if e != nil {
		return nil, e
	}
	var settings M
	if json.Unmarshal([]byte(raw), &settings) != nil || settings == nil {
		return nil, errors.New("资源位置记录损坏，无法确认目录")
	}
	return settings, nil
}

func (s *Service) libraryDefaultDir(key string, create bool) (*os.Root, error) {
	name := libraryDefault[key]
	if name == "" {
		return nil, os.ErrPermission
	}
	return s.openDataFolder(join(s.dataDir, name), create)
}

func (s *Service) openDataFolder(name string, create bool) (*os.Root, error) {
	root, e := os.OpenRoot(s.root)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	if create {
		if e = cacheDir(root, name); e != nil {
			return nil, e
		}
	}
	return openWorkspaceDir(root, name)
}

func customLibraryPath(settings M, key string) string {
	if path, ok := settings[key].(string); ok {
		return path
	}
	return str(obj(settings[key]), "path")
}

func (s *Service) workspaceLocation(key string) string {
	settings, e := s.librarySettings()
	if e != nil || libraryDefault[key] == "" {
		return ""
	}
	if path := customLibraryPath(settings, key); path != "" && librarySubdir[key] != "" {
		return path
	}
	return join(s.root, s.dataDir, libraryDefault[key])
}

// A missing custom volume must not silently redirect writes to the default
// location or recreate its mount path on the system disk.
func (s *Service) libraryDir(key string, create bool) (*os.Root, error) {
	settings, e := s.librarySettings()
	if e != nil {
		return nil, e
	}
	if settings[key] == nil || librarySubdir[key] == "" {
		return s.libraryDefaultDir(key, create)
	}
	path := customLibraryPath(settings, key)
	entry := obj(settings[key])
	if !filepath.IsAbs(path) || path == filepath.Dir(path) || str(entry, "moving_from") != "" {
		return nil, errors.New("所选存储位置不可用或上次移动尚未完成")
	}
	if st, e := os.Lstat(path); e != nil || !st.IsDir() {
		return nil, errors.New("请重新连接存放资源的磁盘")
	}
	if id := str(entry, "identity"); id != "" {
		return openPickedFolder(path, id)
	}
	return os.OpenRoot(path)
}

func libraryDisk(path string) M {
	info, e := disk.Usage(path)
	if e != nil {
		return M{}
	}
	return M{"totalBytes": info.Total, "freeBytes": info.Free}
}
func (s *Service) locations() (M, error) {
	settings, e := s.librarySettings()
	if e != nil {
		return nil, e
	}
	entries := []M{}
	for _, key := range libraryKeys {
		custom := customLibraryPath(settings, key) != ""
		path := s.workspaceLocation(key)
		entry := M{"key": key, "path": path, "custom": custom, "movable": librarySubdir[key] != "", "available": !custom}
		if d, e := s.libraryDir(key, false); e == nil {
			entry["available"] = true
			d.Close()
			entry["disk"] = libraryDisk(path)
		} else if !custom {
			entry["disk"] = libraryDisk(s.root)
		}
		entries = append(entries, entry)
	}
	return M{"locations": entries}, nil
}

func revealLibrary(ctx context.Context, path string, file bool) (any, error) {
	if !filepath.IsAbs(path) {
		return nil, os.ErrPermission
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if file {
			cmd = exec.CommandContext(ctx, "/usr/bin/open", "-R", path)
		} else {
			cmd = exec.CommandContext(ctx, "/usr/bin/open", path)
		}
	case "windows":
		if file {
			cmd = exec.CommandContext(ctx, "explorer.exe", "/select,", path)
		} else {
			cmd = exec.CommandContext(ctx, "explorer.exe", path)
		}
	default:
		if file {
			path = filepath.Dir(path)
		}
		cmd = exec.CommandContext(ctx, "xdg-open", path)
	}
	if e := cmd.Run(); e != nil {
		return nil, errors.New("无法打开文件管理器")
	}
	return M{"ok": true}, nil
}

func (s *Service) libraryMoveFiles(key string, root *os.Root) ([]string, error) {
	files := []string{}
	if key == "uploads" {
		items, e := rows(s.db, "SELECT id FROM library_uploads")
		if e != nil {
			return nil, e
		}
		for _, item := range items {
			if id := str(item, "id"); uploadKey.MatchString(id) {
				if _, e := root.Lstat(id); !os.IsNotExist(e) {
					files = append(files, id)
				}
			}
		}
		return files, nil
	}
	for kind, a := range mediaAreas {
		if key != a.location {
			continue
		}
		sub, e := openWorkspaceDir(root, a.subdir)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		defer sub.Close()
		entries, e := fs.ReadDir(sub.FS(), ".")
		if e != nil {
			return nil, e
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == ".flags.json" {
				files = append(files, join(a.subdir, name))
				continue
			}
			id, ok := strings.CutSuffix(name, a.ext)
			if !ok || !mediaID.MatchString(id) {
				continue
			}
			if _, e = readMediaRecord(sub, kind, id, nil); e != nil {
				continue
			}
			files = append(files, join(a.subdir, name))
			if kind != "image" {
				files = append(files, join(a.subdir, id+".json"))
			}
			if kind == "audio" {
				if _, e = sub.Lstat(id + ".source.wav"); e == nil {
					files = append(files, id+".source.wav")
				}
			}
		}
	}
	return files, nil
}

type libraryCopy struct {
	source, destination os.FileInfo
}

func unchangedLibraryFile(dir *os.Root, path string, expected os.FileInfo) bool {
	info, e := dir.Lstat(path)
	return e == nil && expected != nil && os.SameFile(info, expected) && workspaceFingerprint(info) == workspaceFingerprint(expected)
}

func copyLibraryFile(from, to *os.Root, path string) (*libraryCopy, error) {
	in, e := openWorkspaceFile(from, path)
	if e != nil {
		return nil, e
	}
	defer in.Close()
	info, e := in.Stat()
	if e != nil {
		return nil, e
	}
	if parent := filepath.Dir(path); parent != "." {
		if e = cacheDir(to, parent); e != nil {
			return nil, e
		}
	}
	out, e := to.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return nil, e
	}
	n, e := io.Copy(out, in)
	if e == nil && n != info.Size() {
		e = projectConflict
	}
	if e == nil {
		e = out.Sync()
	}
	written, statErr := out.Stat()
	if e == nil {
		e = statErr
	}
	if e2 := out.Close(); e == nil {
		e = e2
	}
	if e == nil && (!unchangedLibraryFile(from, path, info) || !unchangedLibraryFile(to, path, written)) {
		e = projectConflict
	}
	if e != nil {
		if unchangedLibraryFile(to, path, written) {
			to.Remove(path)
		}
		return nil, e
	}
	return &libraryCopy{source: info, destination: written}, nil
}

// Copy, then publish the new location in SQLite, then remove only the files
// verified unchanged since copying. A failed copy leaves the old directory
// in use. No directory tree selected by the user is ever removed recursively.
func (s *Service) moveLibrary(ctx context.Context, m M) (any, error) {
	key := str(m, "key")
	sub := librarySubdir[key]
	if sub == "" {
		return nil, errors.New("此类文件不可随迁")
	}
	if key != "uploads" {
		s.media.files.Lock()
		defer s.media.files.Unlock()
	}
	settings, e := s.librarySettings()
	if e != nil {
		return nil, e
	}
	from, e := s.libraryDir(key, true)
	if e != nil {
		return nil, e
	}
	defer from.Close()
	var to *os.Root
	if lease := str(m, "nativePathLease"); lease != "" {
		g, e := s.consumeFolder(lease)
		if e != nil {
			return nil, e
		}
		id, e := g.identity()
		if e != nil {
			return nil, e
		}
		dir, e := openPickedFolder(g.path, id)
		if e != nil {
			return nil, e
		}
		defer dir.Close()
		target := join(g.path, sub)
		for _, other := range libraryKeys {
			if path := customLibraryPath(settings, other); path != "" && (beneath(path, target) || beneath(target, path)) {
				return nil, errors.New("请勿与其他资源目录重叠")
			}
		}
		if e = dir.Mkdir(sub, 0700); e != nil && !errors.Is(e, os.ErrExist) {
			return nil, e
		}
		to, e = openWorkspaceDir(dir, sub)
		if e != nil {
			return nil, e
		}
		identity, e := rootIdentity(to)
		if e != nil {
			to.Close()
			return nil, e
		}
		settings[key] = M{"path": target, "identity": identity}
	} else {
		path, ok := m["path"]
		if !ok || path != nil {
			return nil, errors.New("请通过桌面选择器授权存储目录")
		}
		if settings[key] == nil {
			return s.locations()
		}
		to, e = s.libraryDefaultDir(key, true)
		if e != nil {
			return nil, e
		}
		delete(settings, key)
	}
	defer to.Close()
	entries, e := fs.ReadDir(to.FS(), ".")
	if e != nil {
		return nil, e
	}
	for _, entry := range entries {
		if entry.Name() == ".DS_Store" {
			continue
		}
		if entry.IsDir() && (entry.Name() == "inputs" || entry.Name() == "voices") {
			if items, e := fs.ReadDir(to.FS(), entry.Name()); e == nil && len(items) == 0 {
				continue
			}
		}
		return nil, errors.New("目标资源目录已有文件，请选择其他位置")
	}
	files, e := s.libraryMoveFiles(key, from)
	if e != nil {
		return nil, e
	}
	copied := map[string]*libraryCopy{}
	published := false
	defer func() {
		if !published {
			for name, info := range copied {
				if unchangedLibraryFile(to, name, info.destination) {
					to.Remove(name)
				}
			}
		}
	}()
	for _, name := range files {
		if ctx.Err() != nil || !s.owner() {
			return nil, noAccess
		}
		info, e := copyLibraryFile(from, to, name)
		if e != nil {
			return nil, e
		}
		copied[name] = info
	}
	if ctx.Err() != nil || !s.owner() {
		return nil, noAccess
	}
	pinned, err := to.Stat(".")
	visible, statErr := os.Lstat(to.Name())
	if err != nil || statErr != nil || !os.SameFile(pinned, visible) {
		return nil, projectConflict
	}
	for name, info := range copied {
		if !unchangedLibraryFile(to, name, info.destination) || !unchangedLibraryFile(from, name, info.source) {
			return nil, projectConflict
		}
	}
	if e = s.set("library.locations", settings); e != nil {
		return nil, e
	}
	published = true
	res, e := s.locations()
	if e != nil {
		return nil, e
	}
	for name, info := range copied {
		if !unchangedLibraryFile(to, name, info.destination) || !unchangedLibraryFile(from, name, info.source) || from.Remove(name) != nil {
			res["leftBehind"] = from.Name()
		}
	}
	return res, nil
}
