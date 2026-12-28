package native

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"

	"strings"
	"time"
)

var revision = regexp.MustCompile("^[a-fA-F0-9]{7,64}$")
var hashRE = regexp.MustCompile("^[a-fA-F0-9]{64}$")
var hfClient = &http.Client{Transport: func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 35 * time.Second
	t.DisableCompression = true
	return t
}(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
	req.Header.Del("Referer")
	if req.URL.User != nil || len(via) > 8 || req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
		return errors.New("镜像重定向不安全")
	}
	if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
		req.Header.Del("Authorization")
	}
	return nil
}}

func (s *Service) auth(r *http.Request, endpoint string) (string, error) {
	if v := r.Header.Get("X-HF-Token"); v != "" {
		if endpoint != recipeHub {
			return "", errors.New("临时 Hub 令牌只允许发送到官方地址，请在数据源设置为镜像单独配置令牌")
		}
		return v, nil
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	var bound string
	if e = tx.QueryRow("SELECT COALESCE((SELECT json_extract(value_json,'$') FROM app_settings WHERE key='bq_hf_token_endpoint'),'https://huggingface.co')").Scan(&bound); e != nil {
		return "", e
	}
	if bound != endpoint {
		return "", nil
	}
	return s.secret(tx, "hf_token", "default", "")
}

func hfGet(ctx context.Context, endpoint, path, token string, offset int64) (*http.Response, error) {
	req, e := http.NewRequestWithContext(ctx, "GET", endpoint+path, nil)
	if e != nil {
		return nil, e
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	res, e := hfClient.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, temporaryFailure{errors.New("无法连接模型源，请检查网络和镜像地址")}
	}
	return res, nil
}

func (s *Service) proxy(w http.ResponseWriter, r *http.Request) (any, error) {
	p := strings.TrimPrefix(r.URL.Path, "/api/hub/proxy/native")
	if r.Method != "GET" || !regexp.MustCompile(`^/api/(models|datasets)(/[\w.-]+/[\w.-]+)?$`).MatchString(p) {
		return nil, errors.New("无效的目录请求")
	}
	endpoint := s.endpoint()
	token, e := s.auth(r, endpoint)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res, e := hfGet(ctx, endpoint, p+"?"+r.URL.RawQuery, token, 0)
	if e != nil {
		return nil, e
	}
	defer res.Body.Close()
	w.Header().Set("Content-Type", "application/json")
	if link := res.Header.Get("Link"); link != "" {
		w.Header().Set("Link", link)
	}
	w.WriteHeader(res.StatusCode)
	io.Copy(w, io.LimitReader(res.Body, 64<<20))
	return nil, sent
}

type file struct {
	Name   string `json:"rfilename"`
	BlobID string `json:"blobId"`
	Size   int64
	LFS    struct {
		SHA256 string
		Size   int64
	}
}

type manifest struct {
	SHA      string
	Siblings []file
	CardData json.RawMessage
}

func (o modelOrigin) hfManifest(ctx context.Context) (manifest, error) {
	var x manifest
	if !validRepo(o.repo) {
		return x, errors.New("无效仓库 ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	res, e := hfGet(ctx, o.endpoint, "/api/"+o.kind()+"/"+o.repo+"?blobs=true", o.token, 0)
	if e != nil {
		return x, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return x, transportStatus("获取仓库清单失败", res.StatusCode)
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, (32<<20)+1))
	if e != nil {
		return manifest{}, temporaryFailure{errors.New("仓库清单传输中断")}
	}
	if len(raw) > 32<<20 || json.Unmarshal(raw, &x) != nil {
		return manifest{}, errors.New("模型源返回的文件清单无效或过大")
	}
	return x, nil
}

func safeFile(path string) bool {
	if len(path) > 4096 || strings.ContainsAny(path, "\r\n") || !filepath.IsLocal(path) ||
		strings.ContainsAny(path, "\\:\x00") ||
		filepath.ToSlash(filepath.Clean(path)) != path {
		return false
	}
	for _, n := range strings.Split(path, "/") {
		if strings.HasSuffix(n, ".") || strings.HasSuffix(n, " ") ||
			strings.HasPrefix(n, ".") && n != ".gitattributes" && n != ".gitignore" && n != ".huggingface.yml" && n != ".huggingface.yaml" &&
				n != ".modelscope" {
			return false
		}
	}
	return true
}

func (x manifest) plans() map[string][]file {
	out := map[string][]file{}
	extras := map[string]file{}
	for _, f := range x.Siblings {
		if !gguf(f.Name) || engramPrecision(f.Name) != "" {
			continue
		}
		if f.Size == 0 {
			f.Size = f.LFS.Size
		}
		kind := companion(f.Name)
		if kind == "" {
			q := quant(f.Name)
			out[q] = append(out[q], f)
			continue
		}
		if kind == "mmproj" || kind == "mtp" || kind == "dflash" || kind == "dspark" || kind == "draft" {
			if kind != "mmproj" {
				kind = "draft"
			}
			prev := extras[kind]
			if prev.Name == "" ||
				strings.Contains(strings.ToUpper(f.Name), "F16") && !strings.Contains(strings.ToUpper(prev.Name), "F16") {
				extras[kind] = f
			}
		}
	}
	for q, files := range out {
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		for _, k := range []string{"mmproj", "draft"} {
			if f := extras[k]; f.Name != "" {
				files = append(files, f)
			}
		}
		out[q] = files
	}
	return out
}

func (s *Service) variants(r *http.Request, online *manifest) (any, error) {
	query := r.URL.Query()
	id := query.Get("repo_id")
	rows := []M{}
	vision := false
	tables := []M{}
	localPath := query.Get("local_path")
	if query.Get("offline") == "true" || filepath.IsAbs(id) {
		for _, w := range s.inventory() {
			if w.format != "gguf" || companion(w.path) != "" ||
				!(w.path == id || w.repo == id || w.cache == id || snapshotRoot(w.path) == id || filepath.Dir(w.path) == id) {
				continue
			}
			vision = vision || visionProjector(sidecar(w.path, "mmproj"))
			localPath = w.path
			rows = append(
				rows,
				M{
					"quant":      w.q,
					"size_bytes": w.size,
					"filename":   filepath.Base(w.path),
					"downloaded": !w.partial,
					"partial":    w.partial,
					"cache_path": w.cache,
				},
			)
		}
		if len(rows) == 0 && gguf(id) {
			if v, ok := s.find(id, ""); ok {
				rows = append(
					rows,
					M{"quant": v.q, "filename": filepath.Base(id), "size_bytes": v.size, "downloaded": !v.partial},
				)
			}
		}
		if len(rows) == 0 && !gguf(id) {
			for _, v := range s.inventory() {
				if v.format == "mlx" && (v.repo == id || v.path == id || v.cache == id) && v.q != "" {
					rows = append(
						rows,
						M{
							"quant":      v.q,
							"size_bytes": v.size,
							"filename":   v.q + "/",
							"downloaded": !v.partial,
							"partial":    v.partial,
							"cache_path": v.cache,
						},
					)
				}
			}
			return M{"variant_format": "mlx", "variants": rows}, nil
		}
	} else {
		var x manifest
		if online != nil {
			x = *online
		} else {
			o, e := s.modelOrigin(r, id, "")
			if e != nil {
				return nil, e
			}
			x, e = o.manifest(r.Context())
			if e != nil {
				return nil, e
			}
		}
		if folders := msPrecisionFolders(x); len(folders) > 0 && len(x.plans()) == 0 {
			for _, row := range folders {
				for _, v := range s.inventory() {
					if v.repo == id && v.format == "mlx" && v.q == row["quant"] {
						row["downloaded"] = true
						row["cache_path"] = v.cache
						row["update_available"] = !strings.Contains(v.path, x.SHA)
						if row["update_available"] == false {
							break
						}
					}
				}
			}
			return M{"repo_id": id, "variant_format": "mlx", "variants": folders, "loadable_variants": []string{}}, nil
		}
		for _, f := range x.Siblings {
			if precision := engramPrecision(f.Name); precision != "" && safeFile(f.Name) {
				tables = append(tables, M{"precision": precision, "size_bytes": max(f.Size, f.LFS.Size), "downloaded": false})
			}
		}
		for q, files := range x.plans() {
			var size, main int64
			for _, f := range files {
				size += f.Size
				if companion(f.Name) == "" {
					main += f.Size
				}
				vision = vision || companion(f.Name) == "mmproj"
			}
			v, ok := s.find(id, q)
			if local := query.Get("local_path"); local != "" {
				v, ok = s.find(local, q)
			}
			if localPath == "" && ok {
				localPath = v.path
			}
			ok = ok && !v.partial && v.q == q
			rows = append(rows, M{
				"quant":               q,
				"filename":            files[0].Name,
				"size_bytes":          main,
				"download_size_bytes": size,
				"downloaded":          ok,
				"update_available":    ok && (v.size != main || revision.MatchString(x.SHA) && !strings.Contains(v.path, x.SHA)),
				"cache_path":          v.cache,
			})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return str(rows[i], "quant") < str(rows[j], "quant") })
	def := ""
	for _, row := range rows {
		if def == "" || row["quant"] == "Q4_K_M" {
			def = str(row, "quant")
		}
	}
	ready := []string{}
	for _, f := range localTables(localPath) {
		precision := engramPrecision(f)
		ready = append(ready, precision)
		found := false
		for _, row := range tables {
			if row["precision"] == precision {
				row["downloaded"] = true
				row["deletable"] = true
				found = true
			}
		}
		if !found {
			if info, e := os.Stat(f); e == nil {
				tables = append(
					tables,
					M{"precision": precision, "size_bytes": info.Size(), "downloaded": true, "deletable": true},
				)
			}
		}
	}
	if len(tables) > 0 {
		for _, row := range rows {
			row["engram_ready"] = ready
			row["engram_precision"] = "随量化版本"
		}
	}
	return M{
		"engram_tables":    tables,
		"engram_supported": len(tables) > 0,
		"variants":         rows,
		"default_variant":  def,
		"variant_format":   "gguf",
		"loadable":         len(rows) > 0,
		"has_vision":       vision,
		"resolved_locally": filepath.IsAbs(id),
	}, nil
}

type download struct {
	transport                                       string
	xetUsed, xetFallback                            bool
	retries                                         int
	switched                                        bool
	source, revision, endpoint, mirror, dir, update string
	files                                           []string
	staged                                          map[string]string

	repo, q, base, state, problem, path, owner, engram string
	generation, bytes, total                           int64
	completed                                          int64
	fileCount                                          int
	cancel                                             context.CancelFunc
	done                                               chan struct{}
}

func (d *download) working() bool { return d.state == "running" || d.state == "cancelling" }

// A dataset and a model may have exactly the same upstream repository ID.
// Keep their status, cancellation generations and persisted histories separate.
func (s *Service) downloadQueue(dataset bool) (map[string]*download, string) {
	if dataset {
		return s.datasets.jobs, "bq_dataset_download_history"
	}
	return s.jobs, "bq_download_history"
}

func downloadKey(repo, q string, dataset bool) string {
	if dataset {
		repo = strings.ToLower(repo)
	}
	return repo + ":" + q
}

func (d *download) status() M {
	actual := "http"
	if d.xetUsed {
		actual = "xet"
	}
	status := M{
		"requested_transport": d.transport, "xet_fallback": d.xetFallback,
		"retry_count": d.retries, "mirror_switched": d.switched,
		"engram_precision": d.engram,
		"files":            d.files, "hub_source": d.source, "revision": d.revision,
		"download_dir": d.dir, "update_cache_path": d.update,
		"repo_id":          d.repo,
		"variant":          d.q,
		"generation":       d.generation,
		"state":            d.state,
		"transport":        actual,
		"error":            d.problem,
		"downloaded_bytes": d.bytes,
		"expected_bytes":   d.total,
		"complete_on_disk": d.state == "complete",
		"owner":            d.owner,
		"load_attached":    d.owner == "load" || d.owner == "splash",
	}
	if d.owner == "dataset" {
		status["file_count"] = d.fileCount
		status["attempt"] = d.retries + 1
		status["completed_bytes"] = d.completed
		status["progress"] = datasetProgress(d.bytes, d.total, d.state == "complete")
		status["cache_measured"] = true
	}
	return status
}

func (s *Service) startDownload(
	o modelOrigin,
	repo, q, dir, update, owner, engram, rev string,
	files []string,
) (*download, bool, error) {
	if !validRepo(repo) || len(q) > 255 || rev != "" && !revision.MatchString(rev) || strings.ContainsAny(q, "\\/\x00") {
		return nil, false, errors.New("仓库或量化名称无效")
	}
	base := s.cache()
	jobs, history := s.downloadQueue(o.dataset)
	if dir != "" {
		info, e := os.Stat(dir)
		if !filepath.IsAbs(dir) || e != nil || !info.IsDir() {
			return nil, false, errors.New("保存目录无效")
		}
		base = join(dir, "hub")
		s.settingsMu.Lock()
		homes := list(s.get("hugging_face_download_homes", nil))
		found := false
		for _, h := range homes {
			if h == dir {
				found = true
			}
		}
		var err error
		if !found {
			err = s.set("hugging_face_download_homes", append(homes, dir))
		}
		s.settingsMu.Unlock()
		if err != nil {
			return nil, false, err
		}
	}
	folder := "models--" + strings.ReplaceAll(repo, "/", "--")
	if o.dataset {
		folder = datasetFolder(repo)
	}
	if update != "" {
		ok := false
		for _, d := range s.caches() {
			if join(d, folder) == update {
				ok = true
				base = d
			}
		}
		if !ok {
			return nil, false, errors.New("更新位置不匹配")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := downloadKey(repo, q, o.dataset)
	if old := jobs[key]; old != nil && old.working() {
		if old.base != base || old.engram != engram || old.source != o.source || old.endpoint != o.endpoint ||
			old.mirror != o.mirror ||
			rev != "" && rev != old.revision ||
			(old.owner == "stt") != (owner == "stt") ||
			!slices.Equal(old.files, files) && owner != "stt" {
			return nil, false, errors.New("同一仓库正以其他来源、版本、文件范围或位置下载")
		}
		return old, true, nil
	}
	s.generation = max(s.generation+1, now())
	ctx, cancel := context.WithCancel(s.ctx)
	d := &download{
		repo: repo, transport: o.transport, source: o.source, endpoint: o.endpoint, mirror: o.mirror, revision: rev, files: files, dir: dir, update: update,
		q:          q,
		base:       base,
		generation: s.generation,
		cancel:     cancel,
		done:       make(chan struct{}),
		state:      "running",
		owner:      owner,
		engram:     engram,
	}
	jobs[key] = d
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		path, e := s.fetch(ctx, d, o, folder)
		if !o.dataset {
			s.invalidate()
		}
		// Serialize publication with reads and clearing history, without
		// holding the general service lock while waiting for SQLite.
		s.historyMu.Lock()
		defer s.historyMu.Unlock()
		s.mu.Lock()
		// The queue may accept cancellation after publication while history
		// is locked. Keep the verified snapshot but never resume that load.
		if d.state == "cancelling" || ctx.Err() != nil {
			d.state = "cancelled"
		} else if e == nil {
			d.state = "complete"
			d.path = path
		} else {
			d.state = "error"
			d.problem = downloadError(e)
			if o.dataset {
				d.problem = strings.ReplaceAll(d.problem, "模型", "数据集")
			}
		}
		record := encode(d.status())
		close(d.done)
		s.mu.Unlock()
		// Persist only public job fields in this owner's workspace. Authentication,
		// upstream URLs and signed file links never enter the history.
		if _, err := s.db.Exec(`INSERT INTO `+history+`(job,generation,details) VALUES(?,?,?)
   ON CONFLICT(job) DO UPDATE SET generation=excluded.generation, details=excluded.details
   WHERE excluded.generation>=`+history+`.generation`, key, d.generation, record); err != nil {
			s.log("无法保存下载记录")
		}
	}()
	return d, false, nil
}

func (s *Service) transfer(r *http.Request, p string, m M) (any, error) {
	dataset := strings.HasPrefix(p, "hub/datasets/")
	jobs, history := s.downloadQueue(dataset)
	if dataset {
		p = "hub/" + strings.TrimPrefix(p, "hub/datasets/")
	}
	v := r.URL.Query()
	repo, q := v.Get("repo_id"), v.Get("gguf_variant")
	if q == "" {
		q = v.Get("variant")
	}
	if p == "models/download-progress" && v.Get("mlx_load") == "true" {
		q = "@mlx"
	}
	if r.Method == "POST" {
		repo, q = str(m, "repo_id"), str(m, "gguf_variant")
	}
	if p == "hub/download-history" {
		if r.Method != "DELETE" {
			return nil, errors.New("请使用 DELETE 清除记录")
		}
		s.historyMu.Lock()
		defer s.historyMu.Unlock()
		_, err := s.db.Exec("DELETE FROM " + history)
		return M{"cleared": err == nil}, err
	}
	if p == "hub/active-downloads" {
		s.mu.Lock()
		out := []M{}
		for _, d := range jobs {
			if d.working() && (!dataset || repo == "" || strings.EqualFold(repo, d.repo)) {
				out = append(out, d.status())
			}
		}
		s.mu.Unlock()
		response := M{"downloads": out, "native_models": !dataset, "native_datasets": dataset}
		if v.Get("history") == "true" {
			s.historyMu.Lock()
			defer s.historyMu.Unlock()
			rows, e := s.db.Query("SELECT details FROM " + history + " ORDER BY generation DESC LIMIT 100")
			if e != nil {
				return nil, e
			}
			defer rows.Close()
			history := []json.RawMessage{}
			for rows.Next() {
				var raw string
				if e = rows.Scan(&raw); e != nil {
					return nil, e
				}
				if json.Valid([]byte(raw)) {
					history = append(history, json.RawMessage(raw))
				}
			}
			if e = rows.Err(); e != nil {
				return nil, e
			}
			response["history"] = history
		}
		return response, nil
	}
	if p == "hub/download" {
		if r.Method != "POST" {
			return nil, errors.New("请使用 POST 启动下载")
		}
		for _, k := range []string{"repo_id", "transport_mode", "gguf_variant", "engram_precision", "scope_id", "download_dir", "update_cache_path", "hub_source", "revision"} {
			if _, ok := m[k].(string); !ok && m[k] != nil {
				return nil, errors.New("下载参数类型不正确")
			}
		}
		if files, ok := m["files"].([]any); m["files"] != nil && (!ok || len(files) == 0) {
			return nil, errors.New("无效的文件下载范围")
		}
		mode := str(m, "transport_mode")
		if mode == "" && m["use_xet"] == true {
			mode = "xet"
		}
		q, files, e := scopeInput(m)
		if e != nil {
			return nil, e
		}
		if dataset && (q != "" || str(m, "download_dir") != "" || str(m, "update_cache_path") != "") {
			return nil, errors.New("数据集只支持下载到当前缓存的完整仓库")
		}
		o, e := s.hubOrigin(r, repo, str(m, "hub_source"), dataset)
		if e != nil {
			return nil, e
		}
		o.transport, e = s.resolveTransport(o, mode)
		if e != nil {
			return nil, e
		}
		owner := "hub"
		if dataset {
			owner = "dataset"
		} else if q == draftScope {
			family, ok := familyForDraft(repo)
			if !s.owner() || !ok || !slices.Equal(files, family.draftFiles()) || str(m, "hub_source") == "" {
				return nil, noAccess
			}
			o.mirror = ""
			owner = "splash"
		}
		d, attached, e := s.startDownload(
			o,
			repo,
			q,
			str(m, "download_dir"),
			str(m, "update_cache_path"),
			owner,
			str(m, "engram_precision"),
			str(m, "revision"),
			files,
		)
		if e != nil {
			return nil, e
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		out := d.status()
		out["accepted"] = !attached
		out["attached"] = attached
		return out, nil
	}
	if p == "hub/transport-status" || p == "hub/checkpoint-update" {
		return s.preflight(r, repo, q, p == "hub/checkpoint-update", dataset)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := jobs[downloadKey(repo, q, dataset)]
	if d == nil {
		if p == "hub/download/cancel" {
			return nil, errors.New("未找到下载任务")
		}
		return M{"generation": 0, "state": "idle", "attempt": 1, "downloaded_bytes": 0, "expected_bytes": 0}, nil
	}
	if p == "hub/download/cancel" && r.Method == "POST" {
		if m["generation"] != float64(d.generation) {
			return nil, errors.New("下载任务已变更")
		}
		if d.working() {
			d.state = "cancelling"
			d.cancel()
		}
	}
	result := d.status()
	if dataset && p == "hub/download-progress" {
		result["cache_path"] = join(d.base, datasetFolder(d.repo))
		result["target_present"] = d.bytes > 0 || d.state == "complete"
	}
	return result, nil
}

func (s *Service) fetch(ctx context.Context, d *download, o modelOrigin, folder string) (string, error) {
	lock := s.fileLocks[sha256.Sum256([]byte(strings.ToLower(folder)))[0]%byte(len(s.fileLocks))]
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case lock <- struct{}{}:
	}
	defer func() { <-lock }()
	x, e := o.manifest(ctx)
	if e != nil {
		return "", e
	}
	if d.revision != "" && d.revision != x.SHA {
		return "", errors.New("仓库版本已变更，请重新打开下载窗口")
	}
	whisper := d.owner == "stt" && len(d.files) == 0
	if whisper {
		names, err := x.whisperFiles()
		if err != nil {
			return "", err
		}
		s.mu.Lock()
		d.files = names
		s.mu.Unlock()
	}
	files, e := o.plan(x, d.q, d.engram, d.files)
	if e != nil {
		return "", e
	}
	if s.member != nil && !o.dataset && d.owner != "stt" {
		files = memberFiles(files)
		if !slices.ContainsFunc(files, func(f file) bool { return isMediaWeight(f.Name) }) {
			return "", errors.New("成员下载只支持包含 GGUF 或 SafeTensors 权重的仓库")
		}
	}
	s.mu.Lock()
	d.total = planSize(files)
	d.fileCount = len(files)
	d.revision = x.SHA
	s.mu.Unlock()
	if stat, err := os.Lstat(d.base); err == nil && !stat.IsDir() {
		return "", errors.New("缓存目录不能是链接或文件")
	}
	if e = os.MkdirAll(d.base, 0700); e != nil {
		return "", e
	}
	root, e := os.OpenRoot(d.base)
	if e != nil {
		return "", e
	}
	defer root.Close()
	if v, e := root.Lstat(folder); e == nil && !v.IsDir() {
		return "", errors.New("模型缓存目录不能是链接")
	}
	if e = cacheDir(root, join(folder, ".bq-part")); e != nil {
		return "", e
	}
	snap := join(folder, "snapshots", x.SHA)
	// No file becomes visible in snapshots until every member has passed
	// its own digest and the index agrees with the complete pinned manifest.
	d.staged = map[string]string{}
	family, isDraft := familyForDraft(d.repo)
	isDraft = isDraft && d.owner == "splash"
	if isDraft && planSize(files) > family.bytes+(8<<20) {
		return "", errors.New("草稿下载大小与官方清单不符")
	}
	required := map[string]bool{}
	if whisper || isDraft {
		for _, meta := range files {
			if meta.Name != "config.json" {
				continue
			}
			if meta.Size > 2<<20 {
				return "", errors.New("模型配置过大")
			}
			if e = s.transferMember(ctx, d, root, o, x.SHA, folder, meta); e != nil {
				return "", e
			}
			name := join(snap, meta.Name)
			if tmp := d.staged[name]; tmp != "" {
				name = tmp
			}
			if isDraft {
				e = checkStagedDraft(root, name, family, true, required)
			} else {
				e = checkWhisper(root, name)
			}
			if e != nil {
				return "", e
			}
		}
	}
	if e = s.fetchMembers(ctx, d, root, o, x.SHA, folder, files, whisper || isDraft); e != nil {
		return "", e
	}
	if isDraft {
		for _, meta := range files {
			if meta.Name == "config.json" {
				continue
			}
			name := join(snap, meta.Name)
			if tmp := d.staged[name]; tmp != "" {
				name = tmp
			}
			if e = checkStagedDraft(root, name, family, false, required); e != nil {
				return "", e
			}
		}
	}
	if len(required) != 0 {
		return "", incompleteDraft
	}
	if !o.dataset {
		if e = validateIndices(root, folder, x.SHA, files, d.staged); e != nil {
			return "", e
		}
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	if e = cacheDir(root, join(folder, "refs")); e != nil {
		return "", e
	}
	ref := join(folder, "refs/main")
	tmp := fmt.Sprintf("%s.%d", ref, d.generation)
	f, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return "", e
	}
	defer root.Remove(tmp)
	_, e = f.WriteString(x.SHA)
	ce := f.Close()
	if e != nil {
		return "", e
	}
	if ce != nil {
		return "", ce
	}
	if e = ctx.Err(); e != nil {
		return "", e
	}
	if stat, e := root.Lstat(ref); e == nil {
		if !stat.Mode().IsRegular() || stat.Size() > 128 {
			return "", errors.New("已有 main 指针异常，保留原文件")
		}
		data, e := root.ReadFile(ref)
		if e != nil || !revision.MatchString(strings.TrimSpace(string(data))) {
			return "", errors.New("已有 main 文件格式异常，保留原文件")
		}
	} else if !os.IsNotExist(e) {
		return "", e
	}
	// Roll back only entries still linked to this transfer if publication
	// fails. Never remove unrelated files in an existing snapshot.
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	published := []string{}
	committed := false
	defer func() {
		for _, name := range published {
			part := d.staged[name]
			if committed {
				root.Remove(part)
				continue
			}
			a, e := root.Lstat(name)
			b, err := root.Lstat(part)
			if e == nil && err == nil && os.SameFile(a, b) {
				root.Remove(name)
			}
		}
		d.staged = nil
	}()
	for i := len(files) - 1; i >= 0; i-- {
		if e = ctx.Err(); e != nil {
			return "", e
		}
		final := join(snap, files[i].Name)
		if part := d.staged[final]; part != "" {
			if e = root.Link(part, final); e != nil {
				return "", e
			}
			published = append(published, final)
		}
	}
	if e = root.Rename(tmp, ref); e != nil {
		return "", e
	}
	committed = true
	return join(d.base, snap, files[0].Name), nil
}

func verify(ctx context.Context, f *os.File, meta file) error {
	if _, e := f.Seek(0, 0); e != nil {
		return e
	}
	var h hash.Hash = sha256.New()
	expected := meta.LFS.SHA256
	if expected == "" && hashRE.MatchString(meta.BlobID) {
		expected = meta.BlobID
	}
	if expected == "" && gitBlob.MatchString(meta.BlobID) {
		// Small, non-LFS Hub entries carry Git's blob object id.
		h = sha1.New()
		fmt.Fprintf(h, "blob %d\x00", meta.Size)
		expected = meta.BlobID
	}
	buf := make([]byte, 256<<10)
	var size int64
	for {
		if e := ctx.Err(); e != nil {
			return e
		}
		n, e := f.Read(buf)
		if n > 0 {
			if size == 0 && (gguf(meta.Name) || engramPrecision(meta.Name) != "") &&
				(n < 4 || string(buf[:4]) != "GGUF") {
				return errors.New("无效的 GGUF 文件头")
			}
			h.Write(buf[:n])
			size += int64(n)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return e
		}
	}
	if expected == "" {
		return errors.New("文件清单缺少可验证的摘要")
	}
	if size != meta.Size || !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), expected) {
		return errors.New("权重长度或 SHA-256 校验失败")
	}
	return nil
}

func (s *Service) fetchFile(
	ctx context.Context,
	d *download,
	root *os.Root,
	endpoint, token, rev, folder string,
	meta file,
) (result error) {
	final := join(folder, "snapshots", rev, meta.Name)
	if e := cacheDir(root, filepath.Dir(final)); e != nil {
		return e
	}
	var counted int64
	progress := func(n int64) { s.mu.Lock(); d.bytes += n; counted += n; s.mu.Unlock() }
	defer func() {
		if result == nil && d.owner == "dataset" {
			s.mu.Lock()
			d.completed += meta.Size
			s.mu.Unlock()
		}
		if result != nil && ctx.Err() == nil && retryable(result) {
			progress(-counted)
		}
	}()
	if _, e := root.Lstat(final); e == nil {
		st, err := root.Stat(final)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("已有缓存文件异常，已保留原文件")
		}
		old, err := root.Open(final)
		if err != nil {
			return err
		}
		defer old.Close()
		if e = verify(ctx, old, meta); e != nil {
			return e
		}
		progress(meta.Size)
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	part := join(folder, ".bq-part", partialName(endpoint, rev, meta))
	info, statErr := root.Lstat(part)
	if statErr == nil && !info.Mode().IsRegular() {
		return errors.New("临时下载文件异常")
	}
	f, e := root.OpenFile(part, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	if !privatePartialHandle(f) {
		return errors.New("临时下载文件有其他链接，已停止写入")
	}
	if os.IsNotExist(statErr) {
		if e = seedPartial(ctx, root, folder, meta, f); e != nil {
			return e
		}
	}
	off, e := f.Seek(0, io.SeekEnd)
	if e != nil {
		return e
	}
	if off > meta.Size {
		root.Remove(part)
		return errors.New("临时文件过大，请重试")
	}
	xetDone := false
	if off == 0 && meta.Size > 0 && meta.LFS.SHA256 != "" && endpoint == recipeHub && d.source == "huggingface" &&
		(d.transport == "xet" || d.transport == "auto") {
		xetDone, e = s.xetFile(ctx, d, token, rev, meta, f, progress)
		if e != nil {
			if d.transport == "xet" || ctx.Err() != nil || !retryable(e) {
				return e
			}
			s.mu.Lock()
			d.xetFallback = true
			s.mu.Unlock()
		}
	}
	if off < meta.Size && !xetDone {
		o := modelOrigin{source: d.source, endpoint: endpoint, token: token, repo: d.repo, dataset: d.owner == "dataset"}
		if d.source == "modelscope" {
			o.repo = msUpstream(o.kind(), d.repo)
		}
		transferCtx, stop := context.WithCancel(ctx)
		defer stop()
		timeout := time.AfterFunc(90*time.Second, stop)
		defer timeout.Stop()
		res, e := o.open(transferCtx, rev, meta.Name, off)
		if e != nil {
			if transferCtx.Err() != nil && ctx.Err() == nil {
				return temporaryFailure{transferCtx.Err()}
			}
			return e
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case 200:
			if off > 0 {
				// The origin does not support Range. Replace only the private
				// temporary file, then consume this complete response.
				if e = f.Close(); e != nil {
					return e
				}
				if e = root.Remove(part); e != nil {
					return e
				}
				f, e = root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
				if e != nil {
					return e
				}
				defer f.Close()
				off = 0
			}
		case 206:
			if res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", off, meta.Size-1, meta.Size) {
				return errors.New("续传范围不正确")
			}
		default:
			return transportStatus("下载失败", res.StatusCode)
		}
		if res.ContentLength >= 0 && res.ContentLength < meta.Size-off {
			return temporaryFailure{io.ErrUnexpectedEOF}
		}
		if res.ContentLength >= 0 && res.ContentLength != meta.Size-off {
			return errors.New("文件长度与清单不一致")
		}
		progress(off)
		buf := make([]byte, 64<<10)
		var speed float64
		var refresh time.Time
		var written int64
		rd := io.LimitReader(res.Body, meta.Size-off+1)
		for {
			if e = ctx.Err(); e != nil {
				return e
			}
			if time.Now().After(refresh) {
				speed, _ = s.get("download_speed_limit_mbps", 0).(float64)
				refresh = time.Now().Add(time.Second)
			}
			// Keep the queue short at low limits so a live limit change or
			// cancellation cannot leave several minutes of unused reservations.
			size := len(buf)
			if speed > 0 && speed < 8 {
				size = min(size, max(1, int(speed*12500)))
			}
			timeout.Reset(90 * time.Second)
			n, err := rd.Read(buf[:size])
			timeout.Stop()
			if n > 0 {
				if off+written+int64(n) > meta.Size {
					return errors.New("文件长度超过清单")
				}
				if _, e = f.Write(buf[:n]); e != nil {
					return e
				}
				written += int64(n)
				progress(int64(n))
				if e = s.bandwidth.wait(ctx, n, speed); e != nil {
					return e
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				if transferCtx.Err() != nil {
					return temporaryFailure{transferCtx.Err()}
				}
				return temporaryFailure{errors.New("模型文件传输中断，请重试续传")}
			}
		}
		if written+off != meta.Size {
			return io.ErrUnexpectedEOF
		}
	} else {
		progress(off)
	}
	if e = verify(ctx, f, meta); e != nil {
		if ctx.Err() == nil {
			f.Close()
			if root.Remove(part) == nil {
				// Avoid re-importing a corrupt legacy partial on the next retry.
				if empty, err := root.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600); err == nil {
					empty.Close()
				}
			}
		}
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if d.staged != nil {
		s.mu.Lock()
		d.staged[final] = part
		s.mu.Unlock()
		return nil
	}
	if e = root.Link(part, final); e != nil {
		return e
	}
	return root.Remove(part)
}

func partialName(endpoint, rev string, meta file) string {
	digest := meta.LFS.SHA256
	if digest == "" {
		digest = meta.BlobID
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint+"|"+rev+"|"+meta.Name+"|"+digest)))
}
