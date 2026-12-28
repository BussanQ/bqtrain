package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Captured once per request. Neither a settings change nor a redirect can
// select a different provider or carry Hub credentials to ModelScope.
type modelOrigin struct {
	transport                             string
	source, endpoint, repo, token, mirror string
	dataset                               bool
}

func (o modelOrigin) kind() string {
	if o.dataset {
		return "datasets"
	}
	return "models"
}

func (s *Service) modelOrigin(r *http.Request, repo, expected string) (modelOrigin, error) {
	return s.hubOrigin(r, repo, expected, false)
}

func (s *Service) hubOrigin(r *http.Request, repo, expected string, dataset bool) (modelOrigin, error) {
	if !validRepo(repo) {
		return modelOrigin{}, errors.New("无效仓库 ID")
	}
	if s.member != nil && !dataset {
		grant, e := s.member.grant()
		if e != nil || !grant.allowsModel("", repo) {
			return modelOrigin{}, noAccess
		}
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	o := modelOrigin{repo: repo, source: s.source(), dataset: dataset}
	if expected != "" && expected != o.source {
		return o, errors.New("模型源已更改，请重新打开仓库或切回原来源")
	}
	if o.source == "modelscope" {
		o.repo = msUpstream(o.kind(), repo)
		o.endpoint = msOrigin + "/" + o.kind()
		return o, nil
	}
	o.endpoint = s.endpoint()
	o.mirror, _ = s.get("bq_fallback_endpoint", "").(string)
	if !validHubEndpoint(o.endpoint) || !validHubEndpoint(o.mirror) {
		return o, errors.New("无效的模型源端点")
	}
	token, e := s.auth(r, o.endpoint)
	if e != nil {
		return o, errors.New("无法读取 Hugging Face 凭据，请重新设置令牌")
	}
	o.token = token
	return o, nil
}

func (o modelOrigin) manifest(ctx context.Context) (manifest, error) {
	for attempt := 0; ; attempt++ {
		x, e := o.listing(ctx)
		if e == nil || ctx.Err() != nil || !retryable(e) || attempt >= 2 {
			return x, e
		}
		if e = waitRetry(ctx, attempt); e != nil {
			return manifest{}, e
		}
	}
}
func (o modelOrigin) listing(ctx context.Context) (manifest, error) {
	if o.source != "modelscope" {
		return o.hfManifest(ctx)
	}
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	x, e := msListing(ctx, o.kind(), o.repo)
	if ctx.Err() != nil {
		return manifest{}, ctx.Err()
	}
	return x, e
}

var msFilesClient = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
	host := strings.ToLower(r.URL.Hostname())
	if len(via) > 8 || r.URL.User != nil || r.URL.Scheme != "https" || r.URL.Port() != "" && r.URL.Port() != "443" ||
		!(host == "modelscope.cn" || strings.HasSuffix(host, ".modelscope.cn") || strings.HasSuffix(host, ".aliyuncs.com") || strings.HasSuffix(host, ".modelscope.ai")) {
		return errors.New("不安全的文件重定向")
	}
	r.Header.Del("Authorization")
	r.Header.Del("Referer")
	return nil
}}

func (o modelOrigin) open(ctx context.Context, rev, name string, offset int64) (*http.Response, error) {
	u := url.URL{Path: "/" + o.repo + "/resolve/" + rev + "/" + name}
	if o.source != "modelscope" {
		if o.dataset {
			u.Path = "/datasets" + u.Path
		}
		return hfGet(ctx, o.endpoint, u.EscapedPath(), o.token, offset)
	}
	req, e := http.NewRequestWithContext(ctx, "GET", o.endpoint+u.EscapedPath(), nil)
	if e != nil {
		return nil, msInvalid
	}
	req.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	res, e := msFilesClient.Do(req)
	if e != nil {
		return nil, msNetwork
	}
	return res, nil
}

var weightShard = regexp.MustCompile(`(?i)^(.+[-_])([0-9]+)-of-([0-9]+)(\.(?:[\w-]+\.)?(?:safetensors|bin|gguf))$`)
var indexName = regexp.MustCompile(`(?i)\.(safetensors|bin)\.index(?:\.[\w-]+)?\.json$`)
var gitBlob = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)
var scopeName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,100}$`)

func precisionFolders(x manifest) map[string]bool {
	out := map[string]bool{}
	for _, v := range msPrecisionFolders(x) {
		out[str(v, "quant")] = true
	}
	return out
}

// A normal snapshot includes the checkpoint, indices and supporting files.
// Prefer the native checkpoint to redundant alternative exports. Keep
// stand-alone formats when they are the only weights in the repository.
func snapshotFiles(x manifest) []file {
	names := map[string]bool{}
	rootWeights := false
	for _, f := range x.Siblings {
		names[f.Name] = true
		if !strings.Contains(f.Name, "/") &&
			(strings.HasSuffix(f.Name, ".safetensors") || strings.HasPrefix(f.Name, "pytorch_model") && strings.HasSuffix(f.Name, ".bin")) {
			rootWeights = true
		}
	}
	primary := names["model.safetensors"] || names["model.safetensors.index.json"]
	precisions := precisionFolders(x)
	var out []file
	for _, f := range x.Siblings {
		n := f.Name
		dir, _, _ := strings.Cut(n, "/")
		if strings.HasPrefix(path.Base(n), "._") || strings.HasSuffix(n, ".bin.index.json.bak") {
			continue
		}
		if rootWeights &&
			(gguf(n) || dir == "onnx" || dir == "openvino" || dir == "mlx" || strings.HasSuffix(n, ".onnx")) {
			continue
		}
		if primary &&
			(dir == "original" || dir == "metal" || dir == "coreml" || strings.HasPrefix(n, "consolidated") || strings.HasPrefix(n, "tf_model") || strings.HasPrefix(n, "flax_model") || n == "rust_model.ot" || n == "pytorch_model.bin" || n == "pytorch_model.bin.index.json" || strings.HasPrefix(n, "pytorch_model-") && strings.HasSuffix(n, ".bin") || names["config.json"] && precisions[dir]) {
			continue
		}
		if (names["model_index.json"] || names["modular_model_index.json"]) &&
			(strings.HasSuffix(n, ".bin") || strings.HasSuffix(n, ".pt") || strings.HasSuffix(n, ".ckpt")) &&
			names[strings.TrimSuffix(n, path.Ext(n))+".safetensors"] {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (x manifest) plan(q, engram string, wanted []string) ([]file, error) {
	if !revision.MatchString(x.SHA) {
		return nil, errors.New("仓库缺少可验证的提交版本")
	}
	var files []file
	switch {
	case strings.HasPrefix(q, "@"):
		if !scopeName.MatchString(q[1:]) || len(wanted) == 0 {
			return nil, errors.New("请指定有效文件范围")
		}
		requested := map[string]bool{}
		for _, n := range wanted {
			requested[n] = true
		}
		for _, f := range x.Siblings {
			if requested[f.Name] {
				files = append(files, f)
				delete(requested, f.Name)
			}
		}
		if len(requested) != 0 {
			return nil, errors.New("指定文件不在仓库清单内")
		}
	case q == "":
		files = snapshotFiles(x)
	case msPrecision.MatchString(q) && precisionFolders(x)[q]:
		for _, f := range x.Siblings {
			if strings.HasPrefix(f.Name, q+"/") {
				files = append(files, f)
			}
		}
	default:
		files = x.plans()[q]
		if len(files) == 0 {
			return nil, errors.New("未找到指定的量化版本")
		}
		if engram != "" {
			found := false
			for _, f := range x.Siblings {
				if strings.EqualFold(engramPrecision(f.Name), engram) {
					files = append(files, f)
					found = true
					break
				}
			}
			if !found {
				return nil, errors.New("仓库没有所选 Engram 表")
			}
		}
	}
	return verifyManifestFiles(files, false)
}

func verifyManifestFiles(files []file, dataset bool) ([]file, error) {
	for i := range files {
		f := &files[i]
		if f.Size == 0 {
			f.Size = f.LFS.Size
		}
		if !hashRE.MatchString(f.LFS.SHA256) && !hashRE.MatchString(f.BlobID) && !gitBlob.MatchString(f.BlobID) {
			return nil, errors.New("文件清单缺少可验证的摘要，请检查仓库源或镜像")
		}
		if f.LFS.Size != 0 && f.LFS.Size != f.Size {
			return nil, errors.New("清单中的文件大小不一致")
		}
	}
	if e := validateSnapshot(files, dataset); e != nil {
		return nil, e
	}
	return files, nil
}

// Check both numbered shard continuity and the actual index references.
// An entry may only reference another checked file in its own snapshot.
func validateIndices(root *os.Root, folder, rev string, files []file, staged map[string]string) error {
	byName := map[string]bool{}
	for _, f := range files {
		byName[f.Name] = true
	}
	for _, f := range files {
		if !indexName.MatchString(f.Name) {
			continue
		}
		if f.Size > 64<<20 {
			return errors.New("模型索引过大")
		}
		n := join(folder, "snapshots", rev, f.Name)
		if tmp := staged[n]; tmp != "" {
			n = tmp
		}
		reader, err := root.Open(n)
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(reader, f.Size+1))
		reader.Close()
		var idx struct {
			Weights map[string]string `json:"weight_map"`
		}
		if err != nil || json.Unmarshal(raw, &idx) != nil || len(idx.Weights) == 0 {
			return errors.New("模型索引无效")
		}
		for _, weight := range idx.Weights {
			if !safeFile(weight) ||
				strings.Contains(f.Name, ".safetensors.index") && !strings.HasSuffix(weight, ".safetensors") ||
				!byName[path.Join(path.Dir(f.Name), weight)] {
				return errors.New("模型索引引用了缺失或无效的权重分片")
			}
		}
	}
	return nil
}

func validatePlan(files []file) error {
	return validateSnapshot(files, false)
}

func validateSnapshot(files []file, dataset bool) error {
	if len(files) == 0 {
		return errors.New("此仓库没有可下载的文件")
	}
	seen := map[string]bool{}
	var size int64
	for _, f := range files {
		name := strings.ToLower(f.Name)
		badWeights := !dataset && (gguf(f.Name) && f.Size < 24 || f.Size == 0 && modelWeightExt(f.Name) != "")
		if !safeFile(f.Name) || seen[name] || badWeights || f.Size < 0 || f.Size > 1<<42 ||
			f.LFS.SHA256 != "" && !hashRE.MatchString(f.LFS.SHA256) {
			return errors.New("仓库文件名、大小或校验信息异常")
		}
		seen[name] = true
		size += f.Size
		if size > 1<<52 {
			return errors.New("下载清单过大")
		}
	}
	checked := map[string]bool{}
	for _, f := range files {
		n := strings.ToLower(f.Name)
		for dir := path.Dir(n); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return errors.New("清单包含冲突路径")
			}
		}
		if dataset {
			continue
		}
		if a := weightShard.FindStringSubmatch(n); a != nil {
			count, _ := strconv.Atoi(a[3])
			idx, _ := strconv.Atoi(a[2])
			if count < 1 || count > len(files) || idx < 1 || idx > count || len(a[2]) > 8 || len(a[3]) > 8 {
				return errors.New("分片清单不完整")
			}
			if count > 1 {
				base := strings.TrimSuffix(a[1], "-")
				base = strings.TrimSuffix(base, a[4])
				if (path.Base(base) == "model" && a[4] == ".safetensors" || path.Base(base) == "pytorch_model" && a[4] == ".bin") &&
					!seen[base+a[4]+".index.json"] {
					return errors.New("分片权重缺少索引")
				}
			}
			key := a[1] + a[3] + a[4]
			if checked[key] {
				continue
			}
			checked[key] = true
			for i := 1; i <= count; i++ {
				if !seen[fmt.Sprintf("%s%0*d-of-%s%s", a[1], len(a[2]), i, a[3], a[4])] {
					return errors.New("分片清单不完整")
				}
			}
		}
	}
	return nil
}

func planSize(files []file) int64 {
	var total int64
	for _, f := range files {
		total += f.Size
	}
	return total
}

func scopeInput(m M) (string, []string, error) {
	q, scope := str(m, "gguf_variant"), str(m, "scope_id")
	if scope != "" {
		if q != "" || !scopeName.MatchString(scope) || str(m, "update_cache_path") != "" {
			return "", nil, errors.New("无效的文件下载范围")
		}
		q = "@" + scope
	}
	var files []string
	for _, v := range list(m["files"]) {
		name, _ := v.(string)
		if !safeFile(name) {
			return "", nil, errors.New("无效的仓库文件路径")
		}
		files = append(files, name)
	}
	if (scope != "") != (len(files) > 0) || strings.HasPrefix(q, "@") && scope == "" ||
		str(m, "engram_precision") != "" && (q == "" || scope != "") {
		return "", nil, errors.New("请同时指定文件列表和下载范围")
	}
	return q, files, nil
}

// Dataset transfers are handled with the other native workspace routes.
func ModelTransfer(p string) bool {
	switch strings.TrimPrefix(p, "/api/") {
	case "settings/hub",
		"settings/hub/source",
		"settings/hugging-face-token",
		"health",
		sttRoute,
		sttRoute + "/cancel",
		sttRoute + "-status",
		"hub/download-history",
		"hub/download",
		"hub/download/cancel",
		"hub/active-downloads",
		"hub/download-status",
		"hub/transport-status",
		"hub/download-progress",
		"hub/gguf-download-progress",
		"hub/gguf-variants",
		"hub/models-folder",
		"hub/checkpoint-update",
		"models/download-progress",
		"models/browse-folders",
		"settings/download-transport",
		"settings/download-speed-limit",
		"hub/cached-models",
		"hub/cached-gguf":
		return true
	}
	return strings.HasPrefix(p, "/api/hub/modelscope/api/") || strings.HasPrefix(p, "/api/hub/proxy/native/")
}

func downloadError(err error) string {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	var urlErr *url.Error
	switch {
	case errors.As(err, &urlErr):
		return "模型源连接中断，请重试"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return "模型下载超时，请重试"
	case errors.As(err, &pathErr):
		return "无法读写模型缓存，请检查目录、权限和可用空间"
	case errors.As(err, &linkErr):
		return "无法安全写入模型缓存，原有文件已保留"
	case errors.Is(err, io.ErrUnexpectedEOF):
		return "下载中断，文件长度不完整，请重试续传"
	}
	return err.Error()
}

func (s *Service) preflight(r *http.Request, repo, q string, update, dataset bool) (M, error) {
	v := r.URL.Query()
	if !validRepo(repo) {
		return nil, errors.New("无效仓库 ID")
	}
	cache := s.cache()
	folder := "models--" + strings.ReplaceAll(repo, "/", "--")
	if dataset {
		folder = datasetFolder(repo)
	} else if dir := v.Get("download_dir"); dir != "" && filepath.IsAbs(dir) {
		cache = join(dir, "hub")
	}
	if target := v.Get("update_cache_path"); !dataset && target != "" {
		for _, base := range s.caches() {
			if join(base, folder) == target {
				cache = base
				break
			}
		}
	}
	base := join(cache, folder)
	result := M{"hub_source": s.source(), "last_transport": "http", "has_partial": false, "resumable": false}
	if update || v.Get("plan") == "true" {
		o, e := s.hubOrigin(r, repo, v.Get("hub_source"), dataset)
		if e != nil {
			return nil, e
		}
		x, e := o.manifest(r.Context())
		if e != nil {
			return nil, errors.New(downloadError(e))
		}
		if update {
			rev := ""
			for _, row := range s.inventory() {
				if row.repo == repo &&
					(v.Get("load_path") == row.path || v.Get("load_path") == repo && row.cache == base) {
					rev = filepath.Base(snapshotRoot(join(row.path, "config.json")))
					break
				}
			}
			return M{"update_available": revision.MatchString(rev) && rev != x.SHA, "revision": x.SHA}, nil
		}
		if rev := v.Get("revision"); rev != "" && rev != x.SHA {
			return nil, errors.New("仓库版本已变更，请重新打开模型详情")
		}
		files, e := o.plan(x, q, v.Get("engram_precision"), v["files"])
		if e != nil {
			return nil, e
		}
		result["hub_source"], result["revision"], result["expected_bytes"], result["file_count"] = o.source, x.SHA, planSize(
			files,
		), len(
			files,
		)
		for _, f := range files {
			for _, p := range []string{join(base, ".bq-part", partialName(o.endpoint, x.SHA, f)), join(base, "blobs", f.LFS.SHA256+".incomplete")} {
				if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= f.Size {
					result["has_partial"], result["resumable"] = true, true
					return result, nil
				}
			}
		}
		return result, nil
	}
	for _, dir := range []string{".bq-part", "blobs"} {
		files, _ := os.ReadDir(join(base, dir))
		for _, f := range files {
			if dir == "blobs" && !strings.HasSuffix(f.Name(), ".incomplete") {
				continue
			}
			if info, err := f.Info(); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				result["has_partial"], result["resumable"] = true, true
				return result, nil
			}
		}
	}
	return result, nil
}
