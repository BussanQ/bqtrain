package native

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// A repository is either pinned to one local snapshot or a remote manifest.
// A stale explicit cache path must never silently result in a network read.
type datasetRepository struct {
	cache    *datasetCache
	origin   modelOrigin
	repo     string
	snapshot manifest
	viewer   string
}

func (h *datasetRepository) close() {
	if h.cache != nil {
		h.cache.dir.Close()
	}
}

func (s *Service) openDatasetRepository(r *http.Request, sel datasetSelection) (*datasetRepository, error) {
	repo := sel.name
	var alias modelOrigin
	if !validRepo(repo) {
		if !validTrainingRepo(repo) || sel.cache != "" || sel.localOnly ||
			sel.source != "" && sel.source != "huggingface" ||
			sel.revision != "" {
			return nil, errors.New("请提供有效的数据集仓库 ID")
		}
		lookup := r
		if sel.hfToken != "" {
			lookup = r.Clone(r.Context())
			lookup.Header.Set("X-HF-Token", sel.hfToken)
		}
		var e error
		alias, e = s.trainingHubOrigin(lookup, repo, true)
		if e != nil {
			return nil, e
		}
		repo = alias.repo
	}
	h := &datasetRepository{repo: repo}
	if sel.cache != "" || sel.localOnly || sel.preferLocal {
		c, err := s.datasetCache(r.Context(), repo, sel.cache, sel.revision)
		if err == nil {
			h.cache = c
			h.snapshot.SHA = filepath.Base(c.snapshot)
			h.snapshot.Siblings, err = c.members(r.Context())
			if err != nil {
				h.close()
				return nil, err
			}
			return h, nil
		}
		if sel.cache != "" || sel.localOnly || !os.IsNotExist(err) {
			return nil, err
		}
	}
	o := alias
	var err error
	if o.repo == "" {
		o, err = s.hubOrigin(r, repo, sel.source, true)
		if err != nil {
			return nil, err
		}
	}
	// Temporary credentials supplied with a recipe are for Hugging Face
	// only. Check the captured origin, even if settings changed mid-request.
	if sel.hfToken != "" {
		if o.source != "huggingface" || o.endpoint != recipeHub {
			return nil, errors.New("使用临时令牌前，请先选择 Hugging Face 官方端点")
		}
		o.token = sel.hfToken
	}
	h.origin = o
	if o.source == "huggingface" {
		if o.endpoint == "https://huggingface.co" {
			h.viewer = "https://datasets-server.huggingface.co"
		} else if s.get("hub_datasets_server_follows_endpoint", false) == true {
			h.viewer = o.endpoint
		}
	}
	h.snapshot, err = o.manifest(r.Context())
	if err != nil {
		return nil, err
	}
	if !revision.MatchString(h.snapshot.SHA) {
		return nil, errors.New("数据集缺少有效的提交版本")
	}
	if sel.revision != "" && h.snapshot.SHA != sel.revision {
		return nil, errors.New("数据集版本已变更，请重新预览并核对种子数据")
	}
	for i, f := range h.snapshot.Siblings {
		if f.Size == 0 {
			h.snapshot.Siblings[i].Size = f.LFS.Size
		}
	}
	return h, nil
}

func (h *datasetRepository) openRemote(ctx context.Context, f file, offset int64) (io.ReadCloser, error) {
	if !safeFile(f.Name) || f.Size < 0 || f.Size > 1<<42 || offset < 0 || offset > f.Size {
		return nil, errors.New("数据集文件名或大小无效")
	}
	res, err := h.origin.open(ctx, h.snapshot.SHA, f.Name, offset)
	if err != nil {
		return nil, err
	}
	switch {
	case res.StatusCode == http.StatusOK && offset > 0:
		err = errors.New("此数据源无法分段读取，请先下载数据集")
	case res.StatusCode == http.StatusPartialContent:
		if res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", offset, f.Size-1, f.Size) {
			err = errors.New("数据集文件的分段范围无效")
		}
	case res.StatusCode != http.StatusOK:
		err = transportStatus("读取数据集失败", res.StatusCode)
	}
	if err == nil && res.ContentLength >= 0 && f.Size > 0 && res.ContentLength != f.Size-offset {
		err = errors.New("数据集文件长度与清单不一致")
	}
	if err != nil {
		res.Body.Close()
		return nil, err
	}
	return res.Body, nil
}

func (h *datasetRepository) card(ctx context.Context) M {
	if c := datasetCard(h.snapshot.CardData, false); c["configs"] != nil || c["dataset_info"] != nil {
		return c
	}
	for _, f := range h.snapshot.Siblings {
		yaml := f.Name == ".huggingface.yaml" || f.Name == ".huggingface.yml"
		if f.Size <= 0 || f.Size > 2<<20 ||
			(!yaml && f.Name != "README.md" && f.Name != "dataset_infos.json" && f.Name != "dataset_info.json") {
			continue
		}
		var source io.ReadCloser
		var err error
		if h.cache != nil {
			source, err = h.cache.open(f.Name)
		} else {
			source, err = h.openRemote(ctx, f, 0)
		}
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(source, 2<<20+1))
		source.Close()
		if err != nil {
			continue
		}
		c := datasetCard(raw, yaml)
		if c == nil {
			continue
		}
		if f.Name != "README.md" && !yaml {
			return M{"dataset_info": c}
		}
		if c["configs"] != nil || c["dataset_info"] != nil {
			return c
		}
	}
	return nil
}

func (h *datasetRepository) splits(ctx context.Context) ([]*datasetSplit, error) {
	if h.cache != nil && h.cache.processed != nil {
		return h.cache.processed, nil
	}
	return datasetSplits(h.repo, h.snapshot.Siblings, h.card(ctx))
}

// Read the footer and requested column chunks of large remote Parquet files
// through the pinned resolve URL. Retain one small range for nearby reads.
type datasetRange struct {
	mu       sync.Mutex
	ctx      context.Context
	hub      *datasetRepository
	member   file
	start    int64
	window   []byte
	read     int64
	requests int
}

func (r *datasetRange) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 || off >= r.member.Size {
		return 0, io.EOF
	}
	available := int(min(int64(len(p)), r.member.Size-off))
	if off < r.start || off+int64(available) > r.start+int64(len(r.window)) {
		amount := min(r.member.Size-off, int64(max(available, 512<<10)))
		if r.read+amount > 256<<20 || r.requests >= 512 {
			return 0, errors.New("远端数据读取范围过大，请先下载到本机")
		}
		body, err := r.hub.openRemote(r.ctx, r.member, off)
		if err != nil {
			return 0, err
		}
		defer body.Close()
		r.window = make([]byte, amount)
		if _, err = io.ReadFull(body, r.window); err != nil {
			return 0, err
		}
		r.read += amount
		r.requests++
		r.start = off
	}
	n := copy(p, r.window[off-r.start:])
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

func (h *datasetRepository) read(ctx context.Context, f file, d *datasetRows) error {
	if h.cache != nil {
		in, err := h.cache.open(f.Name)
		if err != nil {
			return err
		}
		defer in.Close()
		return d.readFile(ctx, in, f.Name)
	}
	switch strings.ToLower(filepath.Ext(f.Name)) {
	case ".parquet", ".arrow":
		if f.Size > datasetCountBytes {
			rangeReader := &datasetRange{ctx: ctx, hub: h, member: f}
			return d.readColumnar(ctx, rangeReader, f.Size, f.Name)
		}
		in, err := h.openRemote(ctx, f, 0)
		if err != nil {
			return err
		}
		defer in.Close()
		buffer, err := io.ReadAll(io.LimitReader(in, datasetCountBytes+1))
		if err != nil {
			return err
		}
		if int64(len(buffer)) != f.Size {
			return io.ErrUnexpectedEOF
		}
		return d.readColumnar(ctx, bytes.NewReader(buffer), f.Size, f.Name)
	}
	in, err := h.openRemote(ctx, f, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	return d.readText(ctx, in, f.Name, d.preview && f.Size <= datasetCountBytes)
}

// Only the configured service may receive its token. The official public
// viewer is a different origin, and may be unavailable for private datasets.
func (h *datasetRepository) viewerRows(ctx context.Context, p *datasetSplit, d *datasetRows) bool {
	if h.viewer == "" || !d.preview || d.limit <= 0 || d.limit > 100 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	token := ""
	if h.viewer == h.origin.endpoint {
		token = h.origin.token
	}
	q := url.Values{
		"dataset": {h.repo},
		"config":  {p.Config},
		"split":   {p.Split},
		"offset":  {"0"},
		"length":  {fmt.Sprint(d.limit)},
	}
	res, err := hfGet(ctx, h.viewer, "/rows?"+q.Encode(), token, 0)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return false
	}
	var data struct {
		Rows []struct {
			Row       M
			Truncated []string `json:"truncated_cells"`
		}
		Features []struct{ Name string }
		Total    int64 `json:"num_rows_total"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 16<<20)).Decode(&data) != nil || len(data.Rows) == 0 {
		return false
	}
	result := newDatasetRows(d.limit, true)
	for _, f := range data.Features {
		if result.addColumns([]string{f.Name}) != nil {
			return false
		}
	}
	for _, row := range data.Rows {
		if len(row.Truncated) > 0 || result.keep(row.Row) != nil {
			return false
		}
		if result.addColumns(slices.Sorted(maps.Keys(row.Row))) != nil {
			return false
		}
	}
	result.total = data.Total
	result.unknown = data.Total < int64(len(result.rows))
	*d = *result
	return true
}

func (h *datasetRepository) collect(ctx context.Context, p *datasetSplit, d *datasetRows) error {
	if (len(p.files) == 0 || p.files[0].Size > datasetCountBytes) && h.viewerRows(ctx, p, d) {
		return nil
	}
	if len(p.files) == 0 {
		return errors.New("所选分割没有可读取的文件")
	}
	for _, f := range p.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.full() && (!d.preview || h.cache == nil || !strings.EqualFold(filepath.Ext(f.Name), ".parquet")) {
			d.unknown = true
			break
		}
		if err := h.read(ctx, f, d); err != nil {
			return err
		}
	}
	if d.unknown && p.total >= int64(len(d.rows)) {
		d.unknown = false
		d.total = p.total
	}
	return nil
}

func (s *Service) datasetOptions(r *http.Request, m M, local bool) (M, error) {
	repo := strings.TrimSpace(str(m, "dataset_name"))
	h, err := s.openDatasetRepository(r, datasetSelection{name: repo, cache: str(m, "local_path"), localOnly: local})
	if local && (os.IsNotExist(err) || errors.Is(err, datasetCacheMissing) || !validRepo(repo)) {
		return M{"cache_available": false, "splits": []any{}}, nil
	}
	if err != nil {
		return nil, err
	}
	defer h.close()
	options, err := h.splits(r.Context())
	if err != nil {
		return nil, err
	}
	splits := make([]M, 0, len(options))
	for _, v := range options {
		item := M{"dataset": v.Dataset, "config": v.Config, "split": v.Split}
		if v.total >= 0 {
			item["total_rows"] = v.total
		}
		splits = append(splits, item)
	}
	return M{"cache_available": h.cache != nil, "splits": splits, "repo_id": h.repo}, nil
}

type datasetSelection struct {
	name, subset, split, cache, pattern string
	source, revision                    string
	hfToken                             string
	localOnly, preferLocal              bool
}

func (sel *datasetSelection) parseSeedPath() error {
	name := strings.TrimPrefix(sel.name, "hf://")
	if !strings.HasPrefix(name, "datasets/") || validRepo(sel.name) {
		return nil
	}
	u, err := url.Parse(name)
	if err != nil || u.Fragment != "" || len(name) > 8192 {
		return datasetNotAllowed
	}
	parts := strings.SplitN(u.Path, "/", 4)
	if len(parts) < 3 {
		return errors.New("数据集种子路径不完整")
	}
	sel.name = parts[1] + "/" + parts[2]
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return datasetNotAllowed
	}
	if query.Has("subset") {
		sel.subset = query.Get("subset")
	}
	if query.Has("split") {
		sel.split = query.Get("split")
	}
	if query.Has("cache") {
		sel.cache = query.Get("cache")
		if sel.cache == "" {
			return datasetNotAllowed
		}
	}
	sel.revision, sel.source = query.Get("revision"), query.Get("source")
	if query.Has("revision") && !revision.MatchString(sel.revision) ||
		query.Has("source") && sel.source != "huggingface" && sel.source != "modelscope" {
		return datasetNotAllowed
	}
	// Imported recipe seeds may contain a repository-relative glob.
	if len(parts) == 4 && parts[3] != "" {
		sel.pattern = parts[3]
		if strings.Contains(sel.pattern, "..") || strings.ContainsAny(sel.pattern, "\\:\x00") || len(sel.pattern) > 1024 {
			return datasetNotAllowed
		}
	}
	return nil
}

func (s *Service) readDataset(r *http.Request, sel datasetSelection, d *datasetRows) (string, error) {
	if filepath.IsAbs(sel.name) {
		return sel.name, s.localDataset(r.Context(), d, sel.name)
	}
	if err := sel.parseSeedPath(); err != nil {
		return "", err
	}
	if !datasetOption(sel.subset) || !datasetOption(sel.split) {
		return "", errors.New("数据集选项无效")
	}
	h, err := s.openDatasetRepository(r, sel)
	if err != nil {
		return "", err
	}
	defer h.close()
	var selected *datasetSplit
	if sel.pattern != "" {
		selected = &datasetSplit{Dataset: h.repo, Config: sel.subset, Split: sel.split, total: -1}
		for _, f := range h.snapshot.Siblings {
			if datasetReadable(f.Name) && datasetMatch(sel.pattern, f.Name) {
				selected.files = append(selected.files, f)
			}
		}
	} else {
		options, err := h.splits(r.Context())
		if err != nil {
			return "", err
		}
		selected, err = selectDatasetSplit(options, sel.subset, sel.split)
		if err != nil {
			return "", err
		}
	}
	if err = h.collect(r.Context(), selected, d); err != nil {
		return "", err
	}
	resolved := s.datasetSeedPath(h.repo, selected.Config, selected.Split)
	if h.cache != nil {
		resolved += "&cache=" + url.QueryEscape(join(h.cache.path, h.cache.snapshot))
		if selected.revision != "" {
			resolved += "&revision=" + selected.revision
		}
	} else {
		resolved += "&source=" + url.QueryEscape(h.origin.source) + "&revision=" + h.snapshot.SHA
	}
	return resolved, nil
}
