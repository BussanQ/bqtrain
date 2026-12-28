package native

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Purely local advisory lookup, no Hub requests, credentials or changes to a
// pinned training source. The owner must explicitly choose to switch sources.
func (s *Service) trainingCacheStatus(r *http.Request, m M) (M, error) {
	if s.member != nil || !s.owner() || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	out := M{}
	for _, group := range []struct{ path, repo, field string }{{"model_local_path", "model_name", "model"}, {"dataset_local_path", "hf_dataset", "dataset"}} {
		name := str(m, group.path)
		if name == "" {
			continue
		}
		if !filepath.IsAbs(name) {
			return nil, errors.New("缓存位置需要使用绝对路径")
		}
		st, e := os.Stat(name)
		switch {
		case os.IsNotExist(e):
			out[group.field+"_missing"] = true
			out[group.field+"_can_download"] = validRepo(str(m, group.repo))
		case e != nil:
			return nil, errors.New("无法读取已选缓存，请检查访问权限")
		case !st.IsDir() && (group.field != "model" || !st.Mode().IsRegular() || !gguf(name)):
			return nil, errors.New("缓存位置已被替换，请重新选择")
		}
	}
	return out, nil
}

// train/source-status inspects the active download root only. A local
// snapshot is not proof of a complete or current repository. Never probe the
// network or treat the mere presence of a config file as cached weights.
func (s *Service) trainingSources(r *http.Request, m M) (M, error) {
	if r.Method != "POST" || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	result := M{"model": "unknown", "dataset": "unknown", "source": s.source()}
	base := s.cache()
	root, e := os.OpenRoot(base)
	if e == nil {
		defer root.Close()
	}
	for _, key := range []string{"model", "dataset"} {
		repo := str(m, key)
		if !validTrainingRepo(repo) {
			continue
		}
		if os.IsNotExist(e) {
			result[key] = "missing"
			continue
		}
		if e != nil {
			continue
		}
		folder := key + "s--" + strings.ReplaceAll(repo, "/", "--")
		dir, err := openWorkspaceDir(root, folder)
		if os.IsNotExist(err) {
			result[key] = "missing"
			continue
		}
		if err != nil {
			continue
		}
		state, partial := inspectTrainingSource(r.Context(), dir, key)
		dir.Close()
		if r.Context().Err() != nil {
			return nil, r.Context().Err()
		}
		result[key] = state
		if partial > 0 {
			result[key+"_partial_bytes"] = partial
		}
	}
	return result, nil
}

func inspectTrainingSource(ctx context.Context, dir *os.Root, kind string) (string, int64) {
	c := datasetCache{dir: dir, snapshot: currentDatasetSnapshot(dir)}
	bytes, _ := c.partialStats()
	if bytes > 0 {
		return "partial", bytes
	}
	if c.snapshot == "" {
		return "missing", 0
	}
	seen := 0
	state := "missing"
	err := fs.WalkDir(dir.FS(), filepath.ToSlash(c.snapshot), func(path string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		seen++
		if seen > 4096 {
			state = "unknown"
			return fs.SkipAll
		}
		if e != nil {
			return e
		}
		if d.IsDir() {
			return nil
		}
		name := strings.ToLower(d.Name())
		match := kind == "model" &&
			(strings.HasSuffix(name, ".safetensors") || strings.HasSuffix(name, ".bin") || gguf(name)) ||
			kind == "dataset" && datasetPayload(name)
		if !match {
			return nil
		}
		if info, e := dir.Stat(filepath.FromSlash(path)); e == nil && info.Mode().IsRegular() && info.Size() > 0 {
			state = "cached"
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return "unknown", 0
	}
	return state, 0
}
