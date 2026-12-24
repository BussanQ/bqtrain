package native

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Public repository IDs in Studio's modelscope_pages browser contract.
// A same-ID entry overrides an organization-wide rename.
//
//go:embed modelscope_pages.json
var msPageData []byte

const msOrigin = "https://www.modelscope.cn"

var msPages struct {
	Aliases map[string]map[string]string `json:"aliases"`
	Orgs    map[string]string            `json:"orgs"`
	Base    string                       `json:"base"`
}

func init() {
	if err := json.Unmarshal(msPageData, &msPages); err != nil {
		panic(err)
	}
	msPages.Base = msOrigin
}

var msRepo = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}/[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

func msUpstream(kind, id string) string {
	for alias, name := range msPages.Aliases[strings.TrimSuffix(kind, "s")] {
		if strings.EqualFold(alias, id) {
			return name
		}
	}
	if kind == "models" {
		owner, name, _ := strings.Cut(id, "/")
		for org, target := range msPages.Orgs {
			if strings.EqualFold(org, owner) {
				return target + "/" + name
			}
		}
	}
	return id
}

// The browser adapter is public read-only metadata. Do not use the HF
// transport, mirror, saved credentials, request headers or caller URLs.
var (
	msClient     = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	msBadQuery   = errors.New("无效的 ModelScope 查询条件")
	msBadRequest = errors.New("无效的 ModelScope 目录请求")
	msBadID      = errors.New("无效的 ModelScope 仓库 ID")
	msInvalid    = errors.New("ModelScope 返回的目录数据无效")
	msTimeout    = errors.New("请求 ModelScope 超时，请稍后重试")
	msNetwork    = errors.New("无法连接 ModelScope，请检查网络连接")
	msMissing    = errors.New("ModelScope 未找到该仓库或无访问权限")
)

func msRead(ctx context.Context, path string, q url.Values, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, msOrigin+path, nil)
	if err != nil {
		return nil, msInvalid
	}
	req.URL.RawQuery = q.Encode()
	if strings.HasSuffix(path, ".git/info/refs") {
		req.Header.Set("User-Agent", "git/2.45.0")
	}
	res, err := msClient.Do(req)
	if err != nil {
		return nil, msNetwork
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound && path != "/openapi/v1/models" && path != "/openapi/v1/datasets" {
		return nil, msMissing
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ModelScope 返回 HTTP %d", res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, msNetwork
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("ModelScope 目录数据超出大小限制")
	}
	return raw, nil
}

func msJSON[T any](ctx context.Context, path string, q url.Values) (*T, error) {
	raw, err := msRead(ctx, path, q, 16<<20)
	if err != nil {
		return nil, err
	}
	// OpenAPI uses success/data. The file APIs use Code/Success/Data.
	var envelope struct {
		Success *bool
		Code    int
		Data    *T
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return nil, msInvalid
	}
	if envelope.Code == 404 {
		return nil, msMissing
	}
	if envelope.Success != nil && !*envelope.Success || envelope.Code != 0 && envelope.Code != 200 {
		return nil, errors.New("ModelScope 未能完成目录请求")
	}
	if envelope.Data == nil {
		return nil, msInvalid
	}
	return envelope.Data, nil
}

type msItem struct {
	ID                       string
	DisplayName              string `json:"display_name"`
	Created                  string `json:"created_at"`
	Modified                 string `json:"last_modified"`
	Downloads, Likes, Params int64
	Private, Gated           bool
	Tags, Tasks              []string
}

func (v msItem) entry(kind string, filters []string, pipeline string) M {
	var libraries, extra, tasks []string
	var arch string
	for _, tag := range v.Tags {
		key, value, _ := strings.Cut(tag, ":")
		if value == "" {
			continue
		}
		switch key {
		case "library":
			if value == "transformer" {
				value = "transformers"
			}
			libraries = append(libraries, value)
		case "task":
			tasks = append(tasks, value)
		case "license":
			extra = append(extra, tag)
		case "model_type":
			arch = value
		case "custom_tag":
			extra = append(extra, value)
		}
	}
	if len(v.Tasks) > 0 {
		tasks = v.Tasks
	}
	tags := []string{}
	seen := map[string]bool{}
	for _, group := range [][]string{libraries, extra, tasks} {
		for _, name := range group {
			key := strings.ToLower(name)
			if !seen[key] {
				tags = append(tags, name)
				seen[key] = true
			}
		}
	}
	if pipeline != "" && !seen[strings.ToLower(pipeline)] {
		return nil
	}
	for _, f := range filters {
		if f != "" && !seen[strings.ToLower(f)] {
			return nil
		}
	}
	if v.Created == "" {
		v.Created = "1970-01-01T00:00:00Z"
	}
	if v.Modified == "" {
		v.Modified = v.Created
	}
	owner, _, _ := strings.Cut(v.ID, "/")
	row := M{
		"id": v.ID, "_id": v.ID, "author": owner, "tags": tags,
		"downloads": v.Downloads, "downloadsAllTime": v.Downloads, "likes": v.Likes,
		"private": v.Private, "gated": false, "createdAt": v.Created, "lastModified": v.Modified,
	}
	if v.Gated {
		row["gated"] = "manual"
	}
	if kind == "datasets" {
		row["cardData"] = M{"pretty_name": v.DisplayName}
		return row
	}
	row["modelId"] = v.ID
	if len(tasks) > 0 {
		row["pipeline_tag"] = tasks[0]
	}
	if slices.Contains(libraries, "transformers") {
		row["library_name"] = "transformers"
	} else if len(libraries) > 0 {
		row["library_name"] = libraries[0]
	}
	if arch != "" {
		row["config"] = M{"model_type": arch}
	}
	if v.Params > 0 && slices.Contains(libraries, "gguf") {
		info := M{"total": v.Params}
		if arch != "" {
			info["architecture"] = arch
		}
		row["gguf"] = info
	} else if v.Params > 0 && slices.Contains(libraries, "safetensors") {
		row["safetensors"] = M{"total": v.Params, "parameters": M{"BF16": v.Params}}
	}
	return row
}

type msPage struct {
	Models, Datasets []msItem
	Total            *int `json:"total_count"`
}

func msSearch(ctx context.Context, w http.ResponseWriter, kind string, q url.Values) ([]M, error) {
	const size = 50
	page := 1
	if q.Get("p") != "" {
		page, _ = strconv.Atoi(q.Get("p"))
	}
	if page < 1 || page > 100000 || len(q.Get("search")) > 1024 || len(q.Get("author")) > 128 || len(q["filter"]) > 32 {
		return nil, msBadQuery
	}
	params := url.Values{"page_size": {strconv.Itoa(size)}}
	for _, k := range []string{"search", "author"} {
		if v := q.Get(k); v != "" {
			params.Set(k, v)
		}
	}
	order := q.Get("sort")
	switch order {
	case "downloads", "likes":
		params.Set("sort", order)
	case "lastModified", "createdAt":
		params.Set("sort", "last_modified")
	}
	// Like Studio, sort the first two recently updated pages by creation
	// time. For sparse filters, scan at most four pages per user request.
	newest := order == "createdAt" && page == 1 && params.Get("search") == ""
	pages := 1
	if newest {
		pages = 2
	} else if len(q["filter"]) != 0 || q.Get("pipeline_tag") != "" {
		pages = 4
	}
	rows := []M{}
	more := false
	for range pages {
		params.Set("page_number", strconv.Itoa(page))
		data, err := msJSON[msPage](ctx, "/openapi/v1/"+kind, params)
		if err != nil {
			return nil, err
		}
		items := data.Models
		if kind == "datasets" {
			items = data.Datasets
		}
		if items == nil || data.Total == nil || *data.Total < 0 {
			return nil, msInvalid
		}
		for _, v := range items {
			if v.ID == "" {
				continue
			}
			if row := v.entry(kind, q["filter"], q.Get("pipeline_tag")); row != nil {
				rows = append(rows, row)
			}
		}
		more = len(items) > 0 && page*size < *data.Total
		page++
		if !more || !newest && len(rows) > 0 {
			break
		}
	}
	if newest {
		sort.SliceStable(rows, func(i, j int) bool { return str(rows[i], "createdAt") > str(rows[j], "createdAt") })
	}
	if more {
		next := url.Values{"p": {strconv.Itoa(page)}}
		for _, k := range []string{"search", "author", "sort", "filter", "pipeline_tag", "limit", "direction", "full"} {
			next[k] = q[k]
		}
		w.Header().Set("Link", `<?`+next.Encode()+`>; rel="next"`)
	}
	return rows, nil
}

// Pin the file listing to HEAD. File revisions in the REST response refer
// to individual files, not the repository commit.
var msHead = regexp.MustCompile(`([0-9a-f]{40}) (HEAD|refs/heads/master)(?:\x00|\n|$)`)

type msTree struct {
	Files []struct {
		Path, Type, Sha256 string
		IsLFS              bool
		Size               int64
	}
}

func msListing(ctx context.Context, kind, repo string) (manifest, error) {
	var x manifest
	gitPath := "/" + repo + ".git/info/refs"
	if kind == "datasets" {
		gitPath = "/datasets" + gitPath
	}
	refs, err := msRead(ctx, gitPath, url.Values{"service": {"git-upload-pack"}}, 2<<20)
	if err != nil {
		return x, err
	}
	match := msHead.FindSubmatch(refs)
	if match == nil {
		return x, msInvalid
	}
	x.SHA = string(match[1])
	base := "/api/v1/" + kind + "/" + repo + "/repo/"
	path := base + "files"
	params := url.Values{"Recursive": {"true"}, "Revision": {x.SHA}}
	const batch = 500
	if kind == "datasets" {
		path = base + "tree"
		params.Set("Root", "/")
		params.Set("Recursive", "True")
		params.Set("PageSize", strconv.Itoa(batch))
	}
	seen := map[string]bool{}
	for page := 1; page <= 200; page++ {
		if kind == "datasets" {
			params.Set("PageNumber", strconv.Itoa(page))
		}
		tree, err := msJSON[msTree](ctx, path, params)
		if err != nil {
			return x, err
		}
		if tree.Files == nil {
			return x, msInvalid
		}
		for _, v := range tree.Files {
			if v.Type == "tree" || v.Path == "" || kind == "datasets" && v.Path == "dataset_infos.json" {
				continue
			}
			if seen[v.Path] || v.Size < 0 || len(v.Path) > 4096 || len(v.Sha256) > 128 {
				return x, msInvalid
			}
			seen[v.Path] = true
			f := file{Name: v.Path, Size: v.Size, BlobID: v.Sha256}
			if v.IsLFS {
				f.LFS.Size = v.Size
				f.LFS.SHA256 = v.Sha256
			}
			x.Siblings = append(x.Siblings, f)
		}
		if kind == "models" || len(tree.Files) < batch {
			return x, nil
		}
	}
	return x, errors.New("ModelScope 目录数据超出大小限制")
}

// ModelDialog immediately requests variants after reading a model detail.
// Keep only that last public manifest in this workspace, never the request.
type msSnapshot struct {
	repo    string
	expires time.Time
	files   manifest
}

func (s *Service) msLookup(ctx context.Context, w http.ResponseWriter, r *http.Request, p string) (any, error) {
	kind, id, _ := strings.Cut(strings.TrimPrefix(p, "hub/modelscope/api/"), "/")
	q := r.URL.Query()
	variants := p == "hub/gguf-variants"
	if variants {
		kind, id = "models", q.Get("repo_id")
	}
	if kind != "models" && kind != "datasets" || r.Method != "GET" || len(r.URL.RawQuery) > 8192 {
		return nil, msBadRequest
	}
	if !variants && p == "hub/modelscope/api/"+kind {
		return msSearch(ctx, w, kind, q)
	}
	if !msRepo.MatchString(id) || strings.Contains(id, "..") {
		return nil, msBadID
	}
	repo := msUpstream(kind, id)
	if variants {
		s.mu.Lock()
		cached := s.msDetail
		s.mu.Unlock()
		x := cached.files
		if cached.repo != repo || time.Now().After(cached.expires) {
			var err error
			x, err = msListing(ctx, kind, repo)
			if err != nil {
				return nil, err
			}
		}
		if rows := msPrecisionFolders(x); len(rows) > 0 && len(x.plans()) == 0 {
			return M{"repo_id": id, "variants": rows, "variant_format": "mlx", "loadable_variants": []string{}}, nil
		}
		return s.variants(r, &x)
	}
	item, err := msJSON[msItem](ctx, "/openapi/v1/"+kind+"/"+repo, nil)
	if err != nil {
		return nil, err
	}
	if item.ID == "" {
		return nil, msMissing
	}
	item.ID = id
	entry := item.entry(kind, nil, "")
	if expand := q["expand"]; len(expand) > 0 && !slices.Contains(expand, "siblings") && !slices.Contains(expand, "sha") {
		return entry, nil
	}
	x, err := msListing(ctx, kind, repo)
	if err != nil {
		return nil, err
	}
	if kind == "models" && len(x.Siblings) < 10000 {
		s.mu.Lock()
		s.msDetail = msSnapshot{repo: repo, expires: time.Now().Add(30 * time.Second), files: x}
		s.mu.Unlock()
	}
	siblings := make([]M, 0, len(x.Siblings))
	for _, f := range x.Siblings {
		row := M{"rfilename": f.Name, "size": f.Size, "blobId": f.BlobID}
		if f.LFS.SHA256 != "" {
			row["lfs"] = M{"sha256": f.LFS.SHA256, "size": f.Size, "pointerSize": 134}
		}
		siblings = append(siblings, row)
	}
	entry["sha"], entry["siblings"] = x.SHA, siblings
	return entry, nil
}

// MLX repositories can present multiple complete checkpoints in top-level
// precision folders. Only describe the remote files here, never load them.
var msPrecision = regexp.MustCompile(`(?i)^(mlx[-_]?)?([0-9]{1,2}[-_]?bits?([-_][a-z0-9]+)*|bf16|fp16|f16|fp32|f32|fp8|mxfp4|nvfp4)$`)

func msPrecisionFolders(x manifest) []M {
	sizes := map[string]int64{}
	configs, weights := map[string]bool{}, map[string]bool{}
	for _, f := range x.Siblings {
		dir, base, found := strings.Cut(f.Name, "/")
		if !found || strings.Contains(base, "/") || !msPrecision.MatchString(dir) {
			continue
		}
		sizes[dir] += f.Size
		configs[dir] = configs[dir] || base == "config.json"
		weights[dir] = weights[dir] || strings.HasSuffix(strings.ToLower(base), ".safetensors")
	}
	rows := []M{}
	for dir, size := range sizes {
		if configs[dir] && weights[dir] {
			rows = append(rows, M{"quant": dir, "filename": dir + "/", "size_bytes": size, "download_size_bytes": size, "downloaded": false})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i]["size_bytes"].(int64) < rows[j]["size_bytes"].(int64) })
	return rows
}

func (s *Service) msCatalog(w http.ResponseWriter, r *http.Request, p string) (any, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	result, err := s.msLookup(ctx, w, r, p)
	if err == nil {
		return result, nil
	}
	status := http.StatusBadGateway
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return nil, sent
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		status, err = http.StatusGatewayTimeout, msTimeout
	case errors.Is(err, msMissing):
		status = http.StatusNotFound
	case err == msBadQuery, err == msBadRequest, err == msBadID:
		status = http.StatusBadRequest
	}
	fail(w, status, err)
	return nil, sent
}
