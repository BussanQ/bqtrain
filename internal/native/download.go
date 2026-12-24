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
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"bqtrain/internal/studio"
)

var revision = regexp.MustCompile("^[a-fA-F0-9]{7,64}$")
var hashRE = regexp.MustCompile("^[a-fA-F0-9]{64}$")
var hfClient = &http.Client{Transport: func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 35 * time.Second
	t.DisableCompression = true
	return t
}(), CheckRedirect: func(req *http.Request, via []*http.Request) error {
	if len(via) > 8 || req.URL.Scheme != "https" && via[0].URL.Scheme == "https" {
		return errors.New("镜像重定向不安全")
	}
	if req.URL.Host != via[0].URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}}

func (s *Service) auth(r *http.Request) (string, error) {
	for _, k := range []string{"X-Unsloth-HF-Token", "X-HF-Token"} {
		if v := r.Header.Get(k); v != "" {
			return v, nil
		}
	}
	return s.token("")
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
		return nil, errors.New("无法连接模型源，请检查网络和镜像地址")
	}
	return res, nil
}

func (s *Service) proxy(w http.ResponseWriter, r *http.Request) (any, error) {
	p := strings.TrimPrefix(r.URL.Path, "/api/hub/proxy/native")
	if r.Method != "GET" || !regexp.MustCompile(`^/api/(models|datasets)(/[\w.-]+/[\w.-]+)?$`).MatchString(p) {
		return nil, errors.New("无效的目录请求")
	}
	token, e := s.auth(r)
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	res, e := hfGet(ctx, s.endpoint(), p+"?"+r.URL.RawQuery, token, 0)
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
}

func metadata(ctx context.Context, endpoint, repo, token string) (manifest, error) {
	var x manifest
	if !validRepo(repo) {
		return x, errors.New("无效仓库 ID")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	res, e := hfGet(ctx, endpoint, "/api/models/"+repo+"?blobs=true", token, 0)
	if e != nil {
		return x, e
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return x, fmt.Errorf("获取仓库清单失败 HTTP %d", res.StatusCode)
	}
	e = json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&x)
	return x, e
}

func safeFile(path string) bool {
	if !filepath.IsLocal(path) || strings.ContainsAny(path, "\\:\x00") || filepath.ToSlash(filepath.Clean(path)) != path {
		return false
	}
	for _, n := range strings.Split(path, "/") {
		if strings.HasPrefix(n, ".") {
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
			if prev.Name == "" || strings.Contains(strings.ToUpper(f.Name), "F16") && !strings.Contains(strings.ToUpper(prev.Name), "F16") {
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

func validatePlan(files []file) error {
	if len(files) == 0 {
		return errors.New("未找到量化文件")
	}
	seen := map[string]bool{}
	for _, f := range files {
		if !safeFile(f.Name) || seen[f.Name] || f.Size <= 0 || f.Size > 1<<42 || f.LFS.SHA256 != "" && !hashRE.MatchString(f.LFS.SHA256) {
			return errors.New("仓库文件名、大小或校验信息异常")
		}
		seen[f.Name] = true
	}
	for _, f := range files {
		if a := shards.FindStringSubmatch(f.Name); a != nil {
			n, _ := strconv.Atoi(a[2])
			if n < 1 || n > 1024 || n > len(files) {
				return errors.New("分片清单不完整")
			}
			for i := 1; i <= n; i++ {
				if !seen[shards.ReplaceAllString(f.Name, fmt.Sprintf("-%05d-of-%05d.gguf", i, n))] {
					return errors.New("分片清单不完整")
				}
			}
		}
	}
	return nil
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
			if w.format != "gguf" || companion(w.path) != "" || !(w.path == id || w.repo == id || w.cache == id || snapshotRoot(w.path) == id || filepath.Dir(w.path) == id) {
				continue
			}
			vision = vision || sidecar(w.path, "mmproj") != ""
			localPath = w.path
			rows = append(rows, M{"quant": w.q, "size_bytes": w.size, "filename": filepath.Base(w.path), "downloaded": !w.partial, "partial": w.partial, "cache_path": w.cache})
		}
		if len(rows) == 0 && gguf(id) {
			if v, ok := s.find(id, ""); ok {
				rows = append(rows, M{"quant": v.q, "filename": filepath.Base(id), "size_bytes": v.size, "downloaded": !v.partial})
			}
		}
		if len(rows) == 0 && !gguf(id) {
			return nil, pass
		}
	} else {
		var x manifest
		if online != nil {
			x = *online
		} else {
			if strings.Contains(strings.ToLower(id), "mlx") && !strings.Contains(strings.ToLower(id), "gguf") {
				r.Header.Set("X-BQ-Studio", "1")
				return nil, pass
			}
			token, e := s.auth(r)
			if e != nil {
				return nil, e
			}
			x, e = metadata(r.Context(), s.endpoint(), id, token)
			if e != nil {
				return nil, e
			}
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
				tables = append(tables, M{"precision": precision, "size_bytes": info.Size(), "downloaded": true, "deletable": true})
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
	repo, q, base, state, problem, path, owner, engram string
	generation, bytes, total                           int64
	cancel                                             context.CancelFunc
	done                                               chan struct{}
}

func (d *download) working() bool { return d.state == "running" || d.state == "cancelling" }

func (d *download) status() M {
	return M{
		"engram_precision": d.engram,
		"repo_id":          d.repo,
		"variant":          d.q,
		"generation":       d.generation,
		"state":            d.state,
		"transport":        "http",
		"error":            d.problem,
		"downloaded_bytes": d.bytes,
		"expected_bytes":   d.total,
		"complete_on_disk": d.state == "complete",
		"owner":            d.owner,
		"load_attached":    d.owner == "load",
	}
}

func (s *Service) startDownload(repo, q, token, dir, update, owner, engram string) (*download, bool, error) {
	if !validRepo(repo) || q == "" || strings.ContainsAny(q, "\\/\x00") {
		return nil, false, errors.New("仓库或量化名称无效")
	}
	base := s.cache()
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
	endpoint := s.endpoint()
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.jobs[repo+":"+q]; old != nil && old.working() {
		if old.base != base || old.engram != engram {
			return nil, false, errors.New("另一位置正在下载此量化")
		}
		return old, true, nil
	}
	s.generation++
	ctx, cancel := context.WithCancel(s.ctx)
	d := &download{
		repo:       repo,
		q:          q,
		base:       base,
		generation: s.generation,
		cancel:     cancel,
		done:       make(chan struct{}),
		state:      "running",
		owner:      owner,
		engram:     engram,
	}
	s.jobs[repo+":"+q] = d
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		path, e := s.fetch(ctx, d, endpoint, token, folder)
		s.invalidate()
		s.mu.Lock()
		defer s.mu.Unlock()
		if e == nil {
			d.state = "complete"
			d.path = path
		} else if ctx.Err() != nil {
			d.state = "cancelled"
		} else {
			d.state = "error"
			d.problem = e.Error()
		}
		close(d.done)
	}()
	return d, false, nil
}

func (s *Service) transfer(r *http.Request, p string, m M, c *studio.Client) (any, error) {
	v := r.URL.Query()
	repo, q := v.Get("repo_id"), v.Get("gguf_variant")
	if q == "" {
		q = v.Get("variant")
	}
	if r.Method == "POST" {
		repo, q = str(m, "repo_id"), str(m, "gguf_variant")
	}
	if p == "hub/active-downloads" {
		s.mu.Lock()
		out := []M{}
		for _, d := range s.jobs {
			if d.working() {
				out = append(out, d.status())
			}
		}
		s.mu.Unlock()
		return M{"downloads": merged(c, r, "downloads", out)}, nil
	}
	if q == "" || strings.HasPrefix(q, "@") || s.source() == "modelscope" || strings.Contains(strings.ToLower(repo), "mlx") && !strings.Contains(strings.ToLower(repo), "gguf") {
		if p == "hub/download" {
			r.Header.Set("X-BQ-Studio", "1")
		}
		return nil, pass
	}
	if p == "hub/download" && r.Method == "POST" {
		token, e := s.auth(r)
		if e != nil {
			return nil, e
		}
		d, attached, e := s.startDownload(repo, q, token, str(m, "download_dir"), str(m, "update_cache_path"), "hub", str(m, "engram_precision"))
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
	if p == "hub/transport-status" {
		partial := false
		if validRepo(repo) {
			dir := join(s.cache(), "models--"+strings.ReplaceAll(repo, "/", "--"), ".bq-part")
			files, _ := os.ReadDir(dir)
			for _, f := range files {
				if inf, e := f.Info(); e == nil && inf.Size() > 0 {
					partial = true
					break
				}
			}
			if !partial {
				files, _ := os.ReadDir(join(filepath.Dir(dir), "blobs"))
				for _, f := range files {
					if strings.HasSuffix(f.Name(), ".incomplete") {
						partial = true
						break
					}
				}
			}
		}
		return M{"has_partial": partial, "resumable": partial, "last_transport": "http"}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.jobs[repo+":"+q]
	if d == nil {
		if c != nil {
			return nil, pass
		}
		return M{"generation": 0, "state": "idle", "downloaded_bytes": 0, "expected_bytes": 0}, nil
	}
	if p == "hub/download/cancel" && r.Method == "POST" {
		if int64(num(m, "generation")) != d.generation {
			return nil, errors.New("下载任务已变更")
		}
		if d.working() {
			d.state = "cancelling"
			d.cancel()
		}
	}
	return d.status(), nil
}

func (s *Service) fetch(ctx context.Context, d *download, endpoint, token, folder string) (string, error) {
	x, e := metadata(ctx, endpoint, d.repo, token)
	if e != nil {
		return "", e
	}
	if !revision.MatchString(x.SHA) {
		return "", errors.New("仓库缺少可验证的提交版本")
	}
	files := x.plans()[d.q]
	if d.engram != "" && len(files) > 0 {
		found := false
		for _, f := range x.Siblings {
			if strings.EqualFold(engramPrecision(f.Name), d.engram) {
				if f.Size == 0 {
					f.Size = f.LFS.Size
				}
				files = append(files, f)
				found = true
				break
			}
		}
		if !found {
			return "", errors.New("仓库没有所选 Engram 表")
		}
	}
	if e = validatePlan(files); e != nil {
		return "", e
	}
	s.mu.Lock()
	for _, f := range files {
		d.total += f.Size
	}
	s.mu.Unlock()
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
	// Publish the first shard last, after verifying all companions and other shards.
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		// Concurrent quantizations may share the same projector and draft weights.
		hash := sha256.Sum256([]byte(folder + "/" + x.SHA + "/" + f.Name))
		lock := s.fileLocks[int(hash[0])%len(s.fileLocks)]
		select {
		case lock <- struct{}{}:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		e = s.fetchFile(ctx, d, root, endpoint, token, x.SHA, folder, f)
		<-lock
		if e != nil {
			return "", e
		}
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
	}
	if e = root.Rename(tmp, ref); e != nil {
		return "", e
	}
	return join(d.base, snap, files[0].Name), nil
}

func verify(ctx context.Context, f *os.File, meta file) error {
	if _, e := f.Seek(0, 0); e != nil {
		return e
	}
	var h hash.Hash = sha256.New()
	expected := meta.LFS.SHA256
	if expected == "" && len(meta.BlobID) == 40 {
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
			if size == 0 && (n < 4 || string(buf[:4]) != "GGUF") {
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
	if size != meta.Size || expected != "" && !strings.EqualFold(fmt.Sprintf("%x", h.Sum(nil)), expected) {
		return errors.New("权重长度或 SHA-256 校验失败")
	}
	return nil
}

func (s *Service) fetchFile(ctx context.Context, d *download, root *os.Root, endpoint, token, rev, folder string, meta file) error {
	final := join(folder, "snapshots", rev, meta.Name)
	if e := cacheDir(root, filepath.Dir(final)); e != nil {
		return e
	}
	progress := func(n int64) { s.mu.Lock(); d.bytes += n; s.mu.Unlock() }
	if old, e := root.Open(final); e == nil {
		defer old.Close()
		if e = verify(ctx, old, meta); e != nil {
			return e
		}
		progress(meta.Size)
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	part := join(folder, ".bq-part", fmt.Sprintf("%x", sha256.Sum256([]byte(endpoint+"|"+rev+"|"+meta.Name+"|"+meta.LFS.SHA256))))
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
	if off < meta.Size {
		u := url.URL{Path: "/" + d.repo + "/resolve/" + rev + "/" + meta.Name}
		res, e := hfGet(ctx, endpoint, u.EscapedPath(), token, off)
		if e != nil {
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
			return fmt.Errorf("下载失败 HTTP %d", res.StatusCode)
		}
		if res.ContentLength >= 0 && res.ContentLength != meta.Size-off {
			return errors.New("文件长度与清单不一致")
		}
		progress(off)
		speed, _ := strconv.ParseFloat(fmt.Sprint(s.get("download_speed_limit_mbps", 0)), 64)
		buf := make([]byte, 128<<10)
		start := time.Now()
		var written int64
		rd := io.LimitReader(res.Body, meta.Size-off+1)
		for {
			n, err := rd.Read(buf)
			if n > 0 {
				if _, e = f.Write(buf[:n]); e != nil {
					return e
				}
				written += int64(n)
				progress(int64(n))
				if speed > 0 {
					delay := time.Duration(float64(written)*8000/speed) - time.Since(start)
					if delay > 0 {
						select {
						case <-ctx.Done():
							return ctx.Err()
						case <-time.After(delay):
						}
					}
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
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
	if e = root.Link(part, final); e != nil {
		return e
	}
	return root.Remove(part)
}
