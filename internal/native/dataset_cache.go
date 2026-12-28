package native

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var datasetCacheMissing = errors.New("找不到所选数据集缓存，或仓库与路径不匹配")

type datasetCache struct {
	dir            *os.Root
	path, snapshot string
	processed      []*datasetSplit
}

func (s *Service) datasetCaches() []string {
	var result []string
	paths := append(s.caches(), join(s.root, workspaceDir, "cache", "huggingface", "hub"))
	for _, candidate := range append(paths, join(os.Getenv("HF_HOME"), "hub"), join(os.Getenv("XDG_CACHE_HOME"), "huggingface", "hub")) {
		if !filepath.IsAbs(candidate) {
			continue
		}
		candidate = filepath.Clean(candidate)
		if !slices.Contains(result, candidate) {
			result = append(result, candidate)
		}
	}
	return result
}

func openDatasetCache(base, folder string) (*os.Root, error) {
	st, err := os.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, datasetNotAllowed
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openWorkspaceDir(root, folder)
}

func currentDatasetSnapshot(root *os.Root) string {
	if f, err := openWorkspaceFile(root, join("refs", "main")); err == nil {
		data, err := io.ReadAll(io.LimitReader(f, 128))
		f.Close()
		rev := strings.TrimSpace(string(data))
		if err == nil && revision.MatchString(rev) {
			snapshot := join("snapshots", rev)
			if dir, e := openWorkspaceDir(root, snapshot); e == nil {
				dir.Close()
				return snapshot
			}
		}
	}
	// Standalone HF downloads may contain a pinned revision but no refs/main.
	snapshots, err := openWorkspaceDir(root, "snapshots")
	if err != nil {
		return ""
	}
	defer snapshots.Close()
	entries, err := fs.ReadDir(snapshots.FS(), ".")
	if err != nil {
		return ""
	}
	var last int64
	var chosen string
	for _, entry := range entries {
		if !entry.IsDir() || !revision.MatchString(entry.Name()) {
			continue
		}
		if st, e := entry.Info(); e == nil && st.ModTime().UnixNano() > last {
			last = st.ModTime().UnixNano()
			chosen = join("snapshots", entry.Name())
		}
	}
	return chosen
}

// Local hub requests carry a repository ID as well as a cache key. Only
// accept the exact pair from the inventory; never open a caller-supplied root.
func (s *Service) datasetCache(ctx context.Context, repo, selected, pinned string) (*datasetCache, error) {
	if !validRepo(repo) {
		return nil, errors.New("数据集仓库 ID 无效")
	}
	folder := datasetFolder(repo)
	for _, base := range s.datasetCaches() {
		location := join(base, folder)
		explicit := ""
		if pinned != "" {
			explicit = join("snapshots", pinned)
		}
		if selected != "" && selected != location {
			rev := filepath.Base(selected)
			if !revision.MatchString(rev) || selected != join(location, "snapshots", rev) || pinned != "" && rev != pinned {
				continue
			}
			explicit = join("snapshots", rev)
		}
		dir, err := openDatasetCache(base, folder)
		if err != nil {
			continue
		}
		snapshot := currentDatasetSnapshot(dir)
		if explicit != "" {
			opened, e := openWorkspaceDir(dir, explicit)
			if e != nil {
				dir.Close()
				continue
			}
			opened.Close()
			snapshot = explicit
		}
		if snapshot != "" {
			return &datasetCache{dir: dir, path: location, snapshot: snapshot}, nil
		}
		dir.Close()
	}
	for _, location := range s.processedDatasets(ctx, repo, selected, pinned) {
		if c, err := location.open(ctx, pinned); err == nil {
			return c, nil
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if selected != "" {
		return nil, datasetCacheMissing
	}
	return nil, os.ErrNotExist
}

// HF snapshots can contain relative links into this repository's blobs.
// Resolve only that specific link shape, never arbitrary directory aliases.
func (c *datasetCache) member(name string) (string, os.FileInfo, error) {
	if c.snapshot == "" || !safeFile(name) {
		return "", nil, datasetNotAllowed
	}
	file := join(c.snapshot, name)
	st, err := c.dir.Lstat(file)
	if err != nil {
		return "", nil, err
	}
	if st.Mode()&fs.ModeSymlink != 0 {
		target, err := c.dir.Readlink(file)
		if err != nil || filepath.IsAbs(target) {
			return "", nil, datasetNotAllowed
		}
		file = join(filepath.Dir(file), target)
		if filepath.Dir(file) != "blobs" || !workspaceBaseName(filepath.Base(file)) {
			return "", nil, datasetNotAllowed
		}
		st, err = c.dir.Lstat(file)
		if err != nil {
			return "", nil, err
		}
	}
	if !st.Mode().IsRegular() {
		return "", nil, datasetNotAllowed
	}
	return file, st, nil
}

func (c *datasetCache) open(name string) (*os.File, error) {
	if c.processed != nil {
		return openWorkspaceFile(c.dir, join(c.snapshot, name))
	}
	file, st, err := c.member(name)
	if err != nil {
		return nil, err
	}
	f, err := c.dir.OpenFile(file, os.O_RDONLY|workspaceReadFlag, 0)
	if err != nil {
		return nil, err
	}
	if actual, e := f.Stat(); e != nil || !os.SameFile(st, actual) || !privatePartialHandle(f) {
		f.Close()
		return nil, datasetNotAllowed
	}
	return f, nil
}

func (c *datasetCache) members(ctx context.Context) ([]file, error) {
	files := []file{}
	if c.processed != nil {
		for _, split := range c.processed {
			files = append(files, split.files...)
		}
		return files, nil
	}
	if c.snapshot == "" {
		return files, nil
	}
	root := filepath.ToSlash(c.snapshot)
	err := fs.WalkDir(c.dir.FS(), root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if path == root {
			return nil
		}
		name := strings.TrimPrefix(path, root+"/")
		if !safeFile(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		_, st, err := c.member(name)
		if err != nil {
			return nil
		}
		if len(files) >= 200000 {
			return errors.New("数据集文件数量超出上限")
		}
		files = append(files, file{Name: name, Size: st.Size()})
		return nil
	})
	return files, err
}

func (s *Service) cachedDatasets(ctx context.Context) ([]M, error) {
	out := []M{}
	for _, base := range s.datasetCaches() {
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			suffix, ok := strings.CutPrefix(entry.Name(), "datasets--")
			if !ok || !entry.IsDir() {
				continue
			}
			repo := strings.ReplaceAll(suffix, "--", "/")
			if !validRepo(repo) || datasetFolder(repo) != entry.Name() {
				continue
			}
			dir, err := openDatasetCache(base, entry.Name())
			if err != nil {
				continue
			}
			cache := datasetCache{dir: dir, path: join(base, entry.Name()), snapshot: currentDatasetSnapshot(dir)}
			row, err := cache.describe(ctx, repo)
			dir.Close()
			if err == nil && row != nil {
				out = append(out, row)
			}
		}
	}
	for _, location := range s.processedDatasets(ctx, "", "", "") {
		c, err := location.open(ctx, "")
		if err != nil {
			continue
		}
		row, err := c.describe(ctx, location.repo)
		c.dir.Close()
		if err == nil && row != nil {
			out = append(out, row)
		}
	}
	return out, ctx.Err()
}

func (c *datasetCache) describe(ctx context.Context, repo string) (M, error) {
	files, err := c.members(ctx)
	if err != nil {
		return nil, err
	}
	var size, updated int64
	payload := false
	if st, e := c.dir.Stat("."); e == nil {
		updated = st.ModTime().Unix()
	}
	for _, f := range files {
		size += f.Size
		if f.Size > 0 && datasetPayload(f.Name) {
			payload = true
		}
	}
	incomplete, modified := c.partialStats()
	size += incomplete
	partial := incomplete > 0
	updated = max(updated, modified)
	if !partial && !payload {
		return nil, nil
	}
	result := M{"repo_id": repo, "cache_path": c.path, "size_bytes": size, "last_modified": updated, "processed_cache": c.processed != nil, "partial": !payload, "partial_resumable": partial}
	if partial {
		result["partial_transport"] = "http"
	}
	if payload {
		result["load_cache_path"] = join(c.path, c.snapshot)
	}
	return result, nil
}

func (c *datasetCache) partialStats() (size, updated int64) {
	if c.processed != nil {
		return
	}
	for _, folder := range []string{".bq-part", "blobs"} {
		dir, err := openWorkspaceDir(c.dir, folder)
		if err != nil {
			continue
		}
		entries, _ := fs.ReadDir(dir.FS(), ".")
		for _, e := range entries {
			if folder == "blobs" && !strings.HasSuffix(e.Name(), ".incomplete") {
				continue
			}
			if st, err := e.Info(); err == nil && st.Mode().IsRegular() {
				size += st.Size()
				updated = max(updated, st.ModTime().Unix())
			}
		}
		dir.Close()
	}
	return
}

func (s *Service) deleteCachedDataset(ctx context.Context, repo, selected string) (M, error) {
	if !validRepo(repo) || selected == "" {
		return nil, errors.New("请明确选择要删除的数据集缓存副本")
	}
	// Serialize registration of new jobs with deletion, without holding the
	// service mutex during the recursive disk operation.
	s.datasets.mu.Lock()
	defer s.datasets.mu.Unlock()
	s.mu.Lock()
	key := downloadKey(repo, "", true)
	job := s.datasets.jobs[key]
	running := job != nil && job.working()
	s.mu.Unlock()
	if running {
		return nil, errors.New("请先取消数据集下载，等待任务停止后再删除")
	}
	folder := datasetFolder(repo)
	for _, base := range s.datasetCaches() {
		if selected != join(base, folder) {
			continue
		}
		if st, err := os.Lstat(base); err != nil || !st.IsDir() {
			continue
		}
		root, err := os.OpenRoot(base)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		dir, err := openWorkspaceDir(root, folder)
		if err != nil {
			return nil, err
		}
		cache := datasetCache{dir: dir, path: selected, snapshot: currentDatasetSnapshot(dir)}
		row, err := cache.describe(ctx, repo)
		st, statErr := dir.Stat(".")
		dir.Close()
		if err != nil {
			return nil, err
		}
		if row == nil || statErr != nil {
			return nil, errors.New("所选目录不是数据集缓存")
		}
		if actual, err := root.Lstat(folder); err != nil || !os.SameFile(st, actual) || !s.owner() {
			return nil, datasetNotAllowed
		}
		if err = root.RemoveAll(folder); err != nil {
			return nil, err
		}
		s.mu.Lock()
		if job != nil && join(job.base, datasetFolder(job.repo)) == selected {
			delete(s.datasets.jobs, key)
		}
		s.mu.Unlock()
		return M{"status": "deleted", "repo_id": repo}, nil
	}
	for _, location := range s.processedDatasets(ctx, repo, selected, "") {
		if selected != location.path() {
			continue
		}
		cache, err := location.open(ctx, "")
		if err != nil {
			return nil, err
		}
		st, err := cache.dir.Stat(".")
		cache.dir.Close()
		if err != nil {
			return nil, err
		}
		root, err := os.OpenRoot(location.base)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		parent, name, err := workspaceParent(root, location.folder)
		if err != nil {
			return nil, err
		}
		defer parent.Close()
		if actual, err := parent.Lstat(name); err != nil || !os.SameFile(st, actual) || !s.owner() {
			return nil, datasetNotAllowed
		}
		if err := parent.RemoveAll(name); err != nil {
			return nil, err
		}
		return M{"status": "deleted", "repo_id": repo}, nil
	}
	return nil, errors.New("仓库与缓存路径不匹配")
}
