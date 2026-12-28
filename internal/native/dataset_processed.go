package native

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// HF datasets stores its prepared Arrow batches separately from Hub snapshots.
// Some workspaces also contain commit-scoped, hashed snapshot-loads. Treat
// these as independent cache copies so removing one never deletes another.
type processedDataset struct {
	base, folder, data string
	repo, commit       string
}

func (p processedDataset) path() string { return join(p.base, p.folder) }

func (p processedDataset) matches(repo, selected, rev string) bool {
	return validRepo(p.repo) && (repo == "" || strings.EqualFold(p.repo, repo)) &&
		(selected == "" || selected == p.path() || selected == join(p.path(), p.data)) &&
		(rev == "" || p.commit == "" || rev == p.commit)
}

func (s *Service) processedDatasets(ctx context.Context, repo, selected, rev string) []processedDataset {
	roots := []string{os.Getenv("HF_DATASETS_CACHE")}
	for _, base := range s.datasetCaches() {
		if filepath.Base(base) == "hub" {
			roots = append(roots, join(filepath.Dir(base), "datasets"))
		}
	}
	seen := map[string]bool{}
	var out []processedDataset
	for _, base := range roots {
		base = filepath.Clean(base)
		if !filepath.IsAbs(base) || seen[base] || selected != "" && filepath.Dir(selected) != base {
			continue
		}
		seen[base] = true
		if st, err := os.Lstat(base); err != nil || !st.IsDir() {
			continue
		}
		entries, _ := os.ReadDir(base)
		for _, entry := range entries {
			if ctx.Err() != nil {
				return nil
			}
			owner, name, ok := strings.Cut(entry.Name(), "___")
			if !ok || !entry.IsDir() {
				continue
			}
			p := processedDataset{base, entry.Name(), ".", owner + "/" + name, ""}
			if p.matches(repo, selected, rev) {
				out = append(out, p)
			}
		}
	}
	local := workspaceDir + "/cache/hf-datasets/snapshot-loads"
	localRoot := join(s.root, local)
	if selected != "" && !beneath(localRoot, selected) {
		return out
	}
	root, err := openDatasetCache(s.root, local)
	if err != nil {
		return out
	}
	defer root.Close()
	key := func(name string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))[:32] }
	_ = fs.WalkDir(root.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || name == "." || !e.IsDir() {
			return nil
		}
		parts := strings.Split(name, "/")
		if len(parts) <= 2 {
			if len(e.Name()) != 32 || !revision.MatchString(e.Name()) || len(parts) == 2 && repo != "" && e.Name() != key(strings.ToLower(repo)) {
				return fs.SkipDir
			}
			return nil
		}
		if !revision.MatchString(e.Name()) {
			return fs.SkipDir
		}
		f, err := openWorkspaceFile(root, join(name, "metadata.json"))
		if err != nil {
			return fs.SkipDir
		}
		defer f.Close()
		var metadata M
		if json.NewDecoder(io.LimitReader(f, 64<<10)).Decode(&metadata) != nil {
			return fs.SkipDir
		}
		hub := str(metadata, "hub_cache")
		p := processedDataset{s.root, join(local, name), "data", str(metadata, "repo_id"), e.Name()}
		if metadata["complete"] == true && num(metadata, "version") == 1 && metadata["commit_hash"] == p.commit &&
			filepath.IsAbs(hub) && parts[0] == key(hub) && parts[1] == key(strings.ToLower(p.repo)) && p.matches(repo, selected, rev) {
			out = append(out, p)
		}
		return fs.SkipDir
	})
	return out
}

var arrowShard = regexp.MustCompile(`^(.*)-([0-9]{1,8})-of-([0-9]{1,8})$`)

// A processed cache may contain earlier builds, user transformations named
// cache-*.arrow, and several configs. Never mix revisions or partial shards.
func (p processedDataset) open(ctx context.Context, pinned string) (*datasetCache, error) {
	dir, err := openDatasetCache(p.base, p.folder)
	if err != nil {
		return nil, err
	}
	cache := &datasetCache{dir: dir, path: p.path(), snapshot: p.data}
	type build struct {
		updated int64
		options []*datasetSplit
	}
	latest := map[string]build{}
	prefix := filepath.ToSlash(p.data)
	err = fs.WalkDir(dir.FS(), prefix, func(name string, e fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || name == prefix {
			return err
		}
		if e.IsDir() {
			if !safeFile(name) || strings.HasSuffix(name, ".incomplete") || strings.Count(name, "/") > 6 {
				return fs.SkipDir
			}
			return nil
		}
		if e.Name() != "dataset_info.json" || !e.Type().IsRegular() {
			return nil
		}
		rev := p.commit
		if rev == "" {
			rev = filepath.Base(filepath.Dir(name))
		}
		if pinned != "" && rev != pinned {
			return nil
		}
		parent := filepath.Dir(name)
		st, err := e.Info()
		if err != nil || st.Size() > 2<<20 {
			return nil
		}
		f, err := openWorkspaceFile(dir, name)
		if err != nil {
			return nil
		}
		defer f.Close()
		var info struct {
			Config string `json:"config_name"`
			Splits map[string]struct {
				Rows *int64 `json:"num_examples"`
			}
		}
		if json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&info) != nil || len(info.Splits) > 2048 {
			return nil
		}
		if info.Config == "" {
			info.Config = "default"
			if parts := strings.Split(filepath.ToSlash(parent), "/"); len(parts) >= 3 {
				info.Config = parts[len(parts)-3]
			}
		}
		if !datasetOption(info.Config) {
			return nil
		}
		stamp := st.ModTime().UnixNano()
		if old, ok := latest[info.Config]; ok && old.updated >= stamp {
			return nil
		}
		entries, err := fs.ReadDir(dir.FS(), filepath.ToSlash(parent))
		if err != nil || len(entries) > 200000 {
			return nil
		}
		splits := slices.Sorted(maps.Keys(info.Splits))
		var options []*datasetSplit
		for _, split := range splits {
			if !datasetOption(split) {
				continue
			}
			files := arrowSplitFiles(strings.TrimPrefix(filepath.ToSlash(parent), prefix+"/"), entries, split)
			if len(files) == 0 {
				continue
			}
			option := &datasetSplit{Dataset: p.repo, Config: info.Config, Split: split, files: files, total: -1}
			if revision.MatchString(rev) {
				option.revision = rev
			}
			if n := info.Splits[split].Rows; n != nil && *n >= 0 {
				option.total = *n
			}
			options = append(options, option)
		}
		if len(options) > 0 {
			latest[info.Config] = build{stamp, options}
		}
		return nil
	})
	if err != nil || len(latest) == 0 {
		dir.Close()
		if err == nil {
			err = os.ErrNotExist
		}
		return nil, err
	}
	for _, b := range latest {
		cache.processed = append(cache.processed, b.options...)
	}
	sortDatasetSplits(cache.processed)
	return cache, nil
}

func arrowSplitFiles(parent string, entries []fs.DirEntry, split string) []file {
	var files []file
	count, prefix := 0, ""
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".arrow") || strings.HasPrefix(entry.Name(), "cache-") || !safeFile(entry.Name()) {
			continue
		}
		base := strings.TrimSuffix(entry.Name(), ".arrow")
		index, total := 0, 1
		if match := arrowShard.FindStringSubmatch(base); match != nil {
			base = match[1]
			index, _ = strconv.Atoi(match[2])
			total, _ = strconv.Atoi(match[3])
		}
		if base != split && !strings.HasSuffix(base, "-"+split) {
			continue
		}
		st, err := entry.Info()
		if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || index != len(files) || total < 1 ||
			count > 0 && (total != count || prefix != base) {
			return nil
		}
		count, prefix = total, base
		files = append(files, file{Name: filepath.ToSlash(join(parent, entry.Name())), Size: st.Size()})
	}
	if count != len(files) {
		return nil
	}
	return files
}
