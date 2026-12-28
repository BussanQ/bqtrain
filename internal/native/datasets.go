package native

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type datasetState struct {
	mu      sync.Mutex
	allowed map[string]os.FileInfo
	jobs    map[string]*download // protected by Service.mu, like model downloads
}

func (s *Service) initDatasets() error {
	s.datasets.allowed = make(map[string]os.FileInfo)
	s.datasets.jobs = make(map[string]*download)
	if _, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS bq_dataset_download_history(job TEXT PRIMARY KEY,generation INTEGER NOT NULL,details TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS bq_dataset_uploads(id TEXT PRIMARY KEY,size INTEGER,updated INTEGER,count INTEGER,columns_json TEXT NOT NULL);`); err != nil {
		return err
	}
	var last int64
	if err := s.db.QueryRow("SELECT COALESCE(MAX(generation),0) FROM bq_dataset_download_history").Scan(&last); err != nil {
		return err
	}
	s.generation = max(s.generation, last)
	return nil
}

func datasetFolder(repo string) string {
	return "datasets--" + strings.ReplaceAll(repo, "/", "--")
}

func (o modelOrigin) plan(x manifest, q, engram string, wanted []string) ([]file, error) {
	if !o.dataset {
		return x.plan(q, engram, wanted)
	}
	// Dataset files are all part of the snapshot. Applying model-specific
	// preferences would silently omit some training data.
	if !revision.MatchString(x.SHA) {
		return nil, errors.New("数据集缺少可验证的提交版本")
	}
	return verifyManifestFiles(slices.Clone(x.Siblings), true)
}

func (s *Service) datasetsBusy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, d := range s.datasets.jobs {
		if d.working() {
			return true
		}
	}
	return false
}

func (s *Service) AllowDatasetFile(path string) {
	if !s.owner() || !filepath.IsAbs(path) {
		return
	}
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
		s.datasets.mu.Lock()
		s.datasets.allowed[filepath.Clean(path)] = info
		s.datasets.mu.Unlock()
	}
}

func (s *Service) recipeDatasetsDir() string {
	return join(s.root, workspaceDir, "assets", "datasets", "recipes")
}

func (s *Service) datasetSeedPath(repo, subset, split string) string {
	return "hf://datasets/" + repo + "?" + url.Values{"subset": {subset}, "split": {split}}.Encode()
}

func (s *Service) datasetSeed(ctx context.Context, name, subset, split string, limit int) ([]M, []string, error) {
	data, columns, _, err := s.inspectDatasetSeed(ctx, name, subset, split, limit)
	return data, columns, err
}

func (s *Service) inspectDatasetSeed(ctx context.Context, name, subset, split string, limit int) ([]M, []string, string, error) {
	return s.inspectSeedSelection(ctx, datasetSelection{name: name, subset: subset, split: split, preferLocal: true}, limit)
}

func (s *Service) inspectSeedSelection(ctx context.Context, sel datasetSelection, limit int) ([]M, []string, string, error) {
	d := newDatasetRows(limit, false)
	r := (&http.Request{Header: http.Header{}}).WithContext(ctx)
	resolved, err := s.readDataset(r, sel, d)
	if err != nil {
		return nil, nil, "", err
	}
	if len(d.rows) == 0 {
		return nil, nil, "", errors.New("种子数据为空")
	}
	return d.rows, d.columns, resolved, nil
}

func (s *Service) datasetHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	action := strings.TrimPrefix(p, "hub/datasets/")
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	switch r.Method + " " + action {
	case "GET local":
		items, err := s.localDatasetItems()
		return M{"datasets": items}, err
	case "DELETE local/upload":
		return s.deleteDatasetUpload(str(m, "id"))
	case "POST upload":
		data, err := s.datasetUpload(w, r)
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			err = datasetTooLarge
		}
		if errors.Is(err, datasetTooLarge) || errors.Is(err, datasetColumnsTooLarge) {
			fail(w, http.StatusRequestEntityTooLarge, err)
			return nil, sent
		}
		return data, err
	case "POST local-options", "POST hub-options":
		return s.datasetOptions(r, m, action == "local-options")
	case "POST ai-assist-mapping":
		return s.assistDatasetMapping(r.Context(), m)
	case "POST check-format":
		d := newDatasetRows(10, true)
		sel := datasetSelection{name: str(m, "dataset_name"), cache: str(m, "local_path"), subset: str(m, "subset"), split: str(m, "train_split"), localOnly: m["prefer_local_cache"] == true}
		if sel.split == "" {
			sel.split = str(m, "split")
		}
		resolved, err := s.readDataset(r, sel, d)
		if err != nil {
			return nil, err
		}
		if len(d.rows) == 0 {
			return nil, errors.New("数据集中没有可读取的样本")
		}
		out := d.format(m["is_vlm"] == true)
		out["resolved_path"] = resolved
		return out, nil
	case "GET cached":
		items, err := s.cachedDatasets(r.Context())
		return M{"cached": items}, err
	case "DELETE cached":
		return s.deleteCachedDataset(ctx, str(m, "repo_id"), str(m, "cache_path"))
	case "GET active-downloads", "GET download-progress", "GET download-status", "GET transport-status",
		"POST download", "POST download/cancel", "DELETE download-history":
		repo := r.URL.Query().Get("repo_id")
		if r.Method == "POST" {
			repo = str(m, "repo_id")
		}
		if action != "download-history" && (action != "active-downloads" || repo != "") && !validRepo(repo) {
			return nil, errors.New("请提供有效的数据集仓库 ID")
		}
		if action == "download" {
			s.datasets.mu.Lock()
			defer s.datasets.mu.Unlock()
		}
		status, err := s.transfer(r, p, m)
		if err != nil {
			return nil, err
		}
		if r.Method == "POST" {
			respond(w, http.StatusAccepted, status)
			return nil, sent
		}
		if action == "download-progress" && obj(status)["state"] == "idle" {
			return s.idleDatasetProgress(r, repo)
		}
		return status, nil
	}
	return nil, pass
}
