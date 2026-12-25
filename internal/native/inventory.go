package native

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"bqtrain/internal/studio"
)

var join = filepath.Join
var shards = regexp.MustCompile(`(?i)-([0-9]{5})-of-([0-9]{5})\.gguf$`)
var quantRE = regexp.MustCompile(`(?i)(?:^|[._/-])((?:UD-|IQ-|QAT-)?(?:I?Q[0-9][A-Z0-9_]*|BF16|F(?:32|16)|MXFP4|NVFP4))(?:[.-]|$)`)
var repoRE = regexp.MustCompile(`^[\w][\w.-]*/[\w][\w.-]*$`)

func validRepo(id string) bool {
	return repoRE.MatchString(id) && !strings.Contains(id, "..") && !strings.Contains(id, "--") && len(id) <= 193
}

func gguf(n string) bool { return strings.HasSuffix(strings.ToLower(n), ".gguf") }

func quant(n string) string {
	stem := strings.TrimSuffix(shards.ReplaceAllString(filepath.Base(n), ".gguf"), filepath.Ext(n))
	if a := quantRE.FindStringSubmatch(stem); a != nil {
		return strings.ToUpper(a[1])
	}
	return stem
}

func companion(n string) string {
	v := strings.ToLower(filepath.Base(n))
	for _, part := range []string{"mmproj", "engram", "dflash", "dspark", "mtp", "draft", "lora", "adapter", "ggml-vocab", "imatrix"} {
		if strings.HasPrefix(v, part) || strings.Contains(v, "-"+part+"-") && part != "mtp" {
			return part
		}
	}
	return ""
}

type weight struct {
	path, source, repo, cache, q, format, label string
	parts                                       []string
	size, updated                               int64
	partial, splashDraft                        bool
}

func (v weight) row(active string) M {
	name := filepath.Base(v.path)
	if v.repo != "" {
		name = v.repo
	} else if v.label != "" {
		name = v.label
	}
	return M{
		"id":             v.path,
		"inventory_id":   v.path,
		"load_id":        v.path,
		"path":           v.path,
		"model_id":       v.repo,
		"display_name":   name,
		"source":         v.source,
		"model_format":   v.format,
		"format_variant": v.q,
		"cache_path":     v.cache,
		"repo_id":        v.repo,
		"active_cache":   filepath.Dir(v.cache) == active,
		"size_bytes":     v.size,
		"updated_at":     v.updated,
		"last_modified":  v.updated,
		"partial":        v.partial,
		"task":           "text-generation",
		"capabilities":   M{"can_chat": !v.partial, "can_train": v.format != "gguf", "can_delete": v.source != "ollama", "requires_variant": v.cache != "" && v.format == "gguf"},
	}
}

func (s *Service) cache() string {
	if d, _ := s.get("hugging_face_cache_home", "").(string); filepath.IsAbs(d) {
		return join(d, "hub")
	}
	if s.cfg.ShareHub {
		if p := os.Getenv("HF_HUB_CACHE"); filepath.IsAbs(p) {
			return p
		}
		h, _ := os.UserHomeDir()
		return join(h, ".cache/huggingface/hub")
	}
	if s.cfg.CacheDir != "" {
		return s.cfg.CacheDir
	}
	return join(s.root, "huggingface/hub")
}

func (s *Service) caches() []string {
	h, _ := os.UserHomeDir()
	paths := []string{s.cache(), join(s.root, "huggingface/hub"), join(h, ".cache/huggingface/hub"), os.Getenv("HF_HUB_CACHE"), s.cfg.CacheDir}
	for _, k := range []string{"hugging_face_cache_history", "hugging_face_download_homes"} {
		for _, v := range list(s.get(k, nil)) {
			if d, ok := v.(string); ok && filepath.IsAbs(d) {
				paths = append(paths, join(d, "hub"))
			}
		}
	}
	return paths
}

func (s *Service) folders() ([]M, error) {
	rows, e := s.db.Query("SELECT id,path,recursive FROM scan_folders ORDER BY id")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	result := []M{}
	for rows.Next() {
		var id int
		var path string
		var recursive bool
		if e = rows.Scan(&id, &path, &recursive); e != nil {
			return nil, e
		}
		state := "ok"
		if _, e = os.Stat(path); e != nil {
			state = "missing"
			if os.IsPermission(e) {
				state = "permission_denied"
			}
		}
		result = append(result, M{"id": id, "path": path, "recursive": recursive, "status": state})
	}
	return result, rows.Err()
}

func (s *Service) invalidate() { s.scanMu.Lock(); s.scanTime = time.Time{}; s.scanMu.Unlock() }

func diskWeight(path, source, repo, cache string) weight {
	w := weight{path: path, source: source, repo: repo, cache: cache, q: quant(path), format: "gguf"}
	paths := []string{path}
	if a := shards.FindStringSubmatch(path); a != nil {
		count, _ := strconv.Atoi(a[2])
		paths = nil
		if count < 1 || count > 1024 {
			w.partial = true
			return w
		}
		for i := 1; i <= count; i++ {
			paths = append(paths, shards.ReplaceAllString(path, fmt.Sprintf("-%05d-of-%05d.gguf", i, count)))
		}
		w.path = paths[0]
	}
	for _, file := range paths {
		info, e := os.Stat(file)
		if e != nil || !info.Mode().IsRegular() || info.Size() < 24 {
			w.partial = true
			continue
		}
		w.parts = append(w.parts, file)
		w.size += info.Size()
		w.updated = max(w.updated, info.ModTime().Unix())
	}
	return w
}

func (s *Service) inventory() []weight {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if time.Since(s.scanTime) < time.Second {
		return s.scanned
	}
	out := []weight{}
	seen := map[string]bool{}
	scan := func(dir, source, repo, cache string, deep bool) {
		if !filepath.IsAbs(dir) || filepath.Dir(dir) == dir {
			return
		}
		filepath.WalkDir(dir, func(path string, d fs.DirEntry, e error) error {
			if e != nil {
				return nil
			}
			if s.ctx.Err() != nil {
				return fs.SkipAll
			}
			if d.IsDir() {
				if path != dir && (!deep || strings.HasPrefix(d.Name(), ".") || d.Name() == "blobs") {
					return fs.SkipDir
				}
				return nil
			}
			if gguf(path) {
				v := diskWeight(path, source, repo, cache)
				if !seen[v.path] && len(v.parts) > 0 {
					out = append(out, v)
					seen[v.path] = true
				}
			} else if d.Name() == "config.json" || d.Name() == "adapter_config.json" || d.Name() == "model_index.json" || d.Name() == "modular_model_index.json" || cache != "" && modelWeightExt(d.Name()) != "" {
				base := filepath.Dir(path)
				if !seen[base] {
					if row, ok := checkpointWeight(base, source, repo, cache); ok {
						out = append(out, row)
						seen[base] = true
					}
				}
			}
			return nil
		})
	}
	for _, dir := range s.caches() {
		if !filepath.IsAbs(dir) || seen["cache:"+dir] {
			continue
		}
		seen["cache:"+dir] = true
		entries, _ := os.ReadDir(dir)
		for _, d := range entries {
			if !d.IsDir() || !strings.HasPrefix(d.Name(), "models--") {
				continue
			}
			repo := strings.ReplaceAll(strings.TrimPrefix(d.Name(), "models--"), "--", "/")
			if !validRepo(repo) {
				continue
			}
			base := join(dir, d.Name())
			snap := join(base, "snapshots")
			if b, e := os.ReadFile(join(base, "refs/main")); e == nil && revision.MatchString(strings.TrimSpace(string(b))) {
				scan(join(snap, strings.TrimSpace(string(b))), "hf_cache", repo, base, true)
			}
			scan(snap, "hf_cache", repo, base, true)
		}
	}
	h, _ := os.UserHomeDir()
	for _, x := range []struct{ dir, src string }{
		{join(s.root, "models"), "models_dir"},
		{join(s.root, "studio/models"), "models_dir"},
		{join(s.root, "studio/outputs"), "unsloth"},
		{join(s.root, "studio/exports"), "unsloth"},
		{join(h, ".lmstudio/models"), "lmstudio"},
		{join(h, ".cache/lm-studio/models"), "lmstudio"},
		{join(h, ".omlx/models"), "omlx"},
		{join(h, ".hermes/models"), "hermes"},
	} {
		scan(x.dir, x.src, "", "", true)
	}
	out = append(out, ollamaWeights(h, seen)...)
	folders, _ := s.folders()
	for _, f := range folders {
		scan(str(f, "path"), "custom", "", "", f["recursive"] == true)
	}
	s.scanned = out
	s.scanTime = time.Now()
	return out
}

func (s *Service) find(id, q string) (weight, bool) {
	if id == "" {
		return weight{}, false
	}
	if filepath.IsAbs(id) && gguf(id) && (q == "" || strings.EqualFold(q, quant(id))) {
		v := diskWeight(id, "custom", "", "")
		if len(v.parts) > 0 {
			return v, true
		}
	}
	for _, v := range s.inventory() {
		if v.format == "gguf" && (v.path == id || v.repo != "" && v.repo == id || v.cache != "" && (v.cache == id || snapshotRoot(v.path) == id) || filepath.Dir(v.path) == id) && (q == "" || v.q == q) && companion(v.path) == "" {
			return v, true
		}
	}
	return weight{}, false
}

func (s *Service) hub(w http.ResponseWriter, r *http.Request, p string, m M, c *studio.Client) (any, error) {
	q := r.URL.Query()
	if suffix, ok := strings.CutPrefix(p, "hub/modelscope/api/"); ok {
		// The desktop only browses lists and repository details. Leave
		// Studio's revision, tree and paths-info endpoints intact.
		if c != nil && (r.Method != "GET" || strings.Count(suffix, "/") > 2) {
			return nil, pass
		}
		return s.msCatalog(w, r, p)
	}
	if strings.HasPrefix(p, "hub/proxy/native/") {
		return s.proxy(w, r)
	}
	if strings.HasPrefix(p, "hub/scan-folders/") && r.Method == "DELETE" {
		_, e := s.db.Exec("DELETE FROM scan_folders WHERE id=?", strings.TrimPrefix(p, "hub/scan-folders/"))
		s.invalidate()
		return M{"removed": true}, e
	}
	switch p {
	case "hub/scan-folders":
		if r.Method == "POST" {
			dir := str(m, "path")
			info, e := os.Stat(dir)
			if e != nil || !filepath.IsAbs(dir) {
				return nil, errors.New("请选择可访问的绝对路径")
			}
			if !info.IsDir() {
				dir = filepath.Dir(dir)
			}
			dir = filepath.Clean(dir)
			if dir == filepath.Dir(dir) {
				return nil, errors.New("不能扫描文件系统根目录")
			}
			if _, e = s.db.Exec("INSERT INTO scan_folders(path,created_at,recursive) VALUES(?,datetime('now'),?) ON CONFLICT(path) DO UPDATE SET recursive=CASE WHEN ? THEN excluded.recursive ELSE scan_folders.recursive END", dir, m["recursive"] == true, info.IsDir()); e != nil {
				return nil, e
			}
			s.invalidate()
		}
		rows, e := s.folders()
		return M{"folders": rows}, e
	case "models/recommended-folders":
		suggestions := []string{}
		seen := map[string]bool{}
		for _, d := range s.caches() {
			if !seen[d] && filepath.IsAbs(d) {
				if info, e := os.Stat(d); e == nil && info.IsDir() {
					suggestions = append(suggestions, d)
					seen[d] = true
				}
			}
		}
		return M{"folders": suggestions}, nil
	case "models/browse-folders":
		return browse(r, m)
	case "hub/models-folder":
		return M{"path": filepath.Dir(s.cache())}, nil
	case "hub/hidden-models":
		if c != nil {
			return nil, pass
		}
		return M{"needles": []string{"mmproj", "ggml-vocab", "embedding", "whisper"}, "exact_ids": []string{}, "exact_paths": []string{}}, nil
	case "hub/local", "hub/unsloth-models", "hub/cached-gguf", "hub/cached-models", "hub/cached-lora-adapters", "hub/orphan-companions":
		if c != nil && p == "hub/orphan-companions" {
			return nil, pass
		}
		key := "models"
		if strings.HasPrefix(p, "hub/cached-") {
			key = "cached"
		}
		if p == "hub/cached-lora-adapters" {
			key = "adapters"
		}
		if p == "hub/orphan-companions" {
			key = "companions"
		}
		rows := []M{}
		active := s.cache()
		weights := s.inventory()
		all := obj(s.get(overrides, nil))
		global := s.defaultEngine()
		for _, v := range weights {
			part := companion(v.path)
			if key == "adapters" {
				if part == "adapter" || part == "lora" {
					rows = append(rows, M{"repo_id": v.repo, "filename": filepath.Base(v.path), "path": v.path})
				}
				continue
			}
			if key == "companions" {
				if part != "" && v.cache != "" && !hasMain(weights, v.cache) {
					rows = append(rows, s.describe(v, v.row(active)))
				}
				continue
			}
			prefs, _ := resolveOverride(all, v.path, v.q, v.repo)
			if part != "" && v.format == "gguf" {
				continue
			}
			if p == "hub/local" && v.cache == "" && v.source != "unsloth" || p == "hub/unsloth-models" && v.source == "unsloth" || key == "cached" && v.cache != "" && (p == "hub/cached-gguf") == (v.format == "gguf") {
				row := s.describeWith(v, v.row(active), prefs, global)
				if c != nil && key == "models" && v.format != "gguf" && v.format != "mlx" && row["engine"] != "splash" && row["engine"] != "mlx-lm" {
					continue
				}
				rows = append(rows, row)
			}
		}
		if key == "models" {
			rows = merged(c, r, key, rows)
		}
		return M{key: rows, "models_dir": join(s.root, "models"), "hf_cache_dir": active, "scan_confirmed": true}, nil
	case "hub/local/delete", "hub/local/reveal", "hub/delete-impact", "hub/delete-cached", "models/reveal-cached-model":
		v, e := s.manageFiles(p, r.Method, m)
		if e == pass && r.Method != "GET" {
			r.Header.Set("X-BQ-Studio", "1")
		}
		return v, e
	case "hub/engram-table":
		return s.removeEngram(r, m)
	case "hub/gguf-variants":
		if s.source() == "modelscope" && !filepath.IsAbs(q.Get("repo_id")) {
			if q.Get("offline") != "true" {
				return s.msCatalog(w, r, p)
			}
		}
		return s.variants(r, nil)
	case "hub/download-history", "hub/checkpoint-update", "models/download-progress", "hub/download", "hub/active-downloads", "hub/transport-status", "hub/download-status", "hub/download/cancel", "hub/gguf-download-progress", "hub/download-progress":
		return s.transfer(r, p, m)
	}
	return nil, pass
}

func hasMain(weights []weight, base string) bool {
	for _, v := range weights {
		if v.cache == base && companion(v.path) == "" {
			return true
		}
	}
	return false
}

func (s *Service) manageFiles(p, method string, m M) (any, error) {
	s.invalidate()
	all := s.inventory()
	cache, path, q := str(m, "cache_path"), str(m, "path"), str(m, "variant")
	var files []string
	var total int64
	if m["only_if_orphan"] == true && hasMain(all, cache) {
		return nil, errors.New("配套文件仍在使用")
	}
	for _, v := range all {
		if strings.HasPrefix(p, "hub/local/") {
			if v.cache != "" || v.path != path || v.path != str(m, "id") {
				continue
			}
		} else if cache == "" || cache != v.cache || v.repo != str(m, "repo_id") || q != "" && q != v.q {
			continue
		}
		if v.source == "ollama" && !strings.Contains(p, "reveal") {
			return nil, errors.New("请在 Ollama 中管理共享权重")
		}
		if v.format != "gguf" {
			s.mu.Lock()
			blocked := s.loading != nil
			for _, srv := range s.models {
				if srv.uses(v.path) || cache != "" && strings.HasPrefix(srv.file, cache+string(filepath.Separator)) {
					blocked = true
				}
			}
			s.mu.Unlock()
			if blocked && !strings.Contains(p, "reveal") {
				return nil, errors.New("请先等待加载完成并卸载使用此目录的模型")
			}
			if path != "" || cache != "" {
				return nil, pass
			}
			return nil, errors.New("未指定模型")
		}
		if q != "" && companion(v.path) != "" {
			continue
		}
		files = append(files, v.parts...)
		for _, f := range v.parts {
			if inf, e := os.Lstat(f); e == nil && inf.Mode().IsRegular() {
				total += inf.Size()
			}
		}
	}
	if len(files) == 0 {
		if !gguf(path) && !strings.Contains(strings.ToLower(str(m, "repo_id")), "gguf") {
			return nil, pass
		}
		return nil, errors.New("模型已移动或未登记")
	}
	if strings.Contains(p, "reveal") && method == "POST" {
		cmd := exec.Command("open", "-R", files[0])
		if runtime.GOOS == "linux" {
			cmd = exec.Command("xdg-open", filepath.Dir(files[0]))
		} else if runtime.GOOS == "windows" {
			cmd = exec.Command("explorer", "/select,", files[0])
		}
		return M{"ok": true}, cmd.Run()
	}
	if p == "hub/delete-impact" && method == "POST" {
		blocked := []string{}
		s.mu.Lock()
		for _, srv := range s.models {
			for _, file := range files {
				if srv.uses(file) {
					blocked = append(blocked, srv.id)
					break
				}
			}
		}
		s.mu.Unlock()
		return M{"blocked_by": blocked, "reclaimed_bytes": total, "retained_companions": []M{}, "freeable_companions": []M{}, "delete_with": []M{}}, nil
	}
	if method != "DELETE" || (p != "hub/delete-cached" && p != "hub/local/delete") {
		return nil, errors.New("不支持此操作")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loading != nil {
		return nil, errors.New("请等待模型加载完成")
	}
	for _, d := range s.jobs {
		if d.working() && d.repo == str(m, "repo_id") {
			return nil, errors.New("模型正在下载")
		}
	}
	for _, f := range files {
		for _, srv := range s.models {
			if srv.uses(f) {
				return nil, errors.New("请先卸载模型")
			}
		}
	}
	// Never recurse or follow a snapshot symlink to delete a shared blob.
	for _, f := range files {
		info, e := os.Lstat(f)
		if e != nil || (!info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0) {
			return nil, errors.New("文件状态已变化")
		}
	}
	for _, f := range files {
		if e := os.Remove(f); e != nil {
			return nil, e
		}
	}
	s.invalidate()
	return M{"deleted": true}, nil
}

func browse(r *http.Request, m M) (M, error) {
	dir := r.URL.Query().Get("path")
	home, _ := os.UserHomeDir()
	if dir == "" {
		dir = home
	}
	if r.Method == "POST" {
		name := str(m, "name")
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
			return nil, errors.New("无效目录名")
		}
		dir = join(str(m, "parent"), name)
		if !filepath.IsAbs(dir) {
			return nil, errors.New("需要绝对路径")
		}
		if e := os.Mkdir(dir, 0700); e != nil {
			return nil, e
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	out := []M{}
	n := 0
	for _, f := range entries {
		hidden := strings.HasPrefix(f.Name(), ".")
		if hidden && r.URL.Query().Get("show_hidden") != "true" {
			continue
		}
		if f.IsDir() {
			out = append(out, M{"name": f.Name(), "hidden": hidden})
		} else if gguf(f.Name()) {
			n++
		}
	}
	return M{"current": dir, "parent": filepath.Dir(dir), "places": []M{{"path": home, "label": "主目录"}}, "entries": out, "model_files_here": n}, nil
}

func snapshotRoot(path string) string {
	for d := filepath.Dir(path); d != filepath.Dir(d); d = filepath.Dir(d) {
		if filepath.Base(filepath.Dir(d)) == "snapshots" && revision.MatchString(filepath.Base(d)) {
			return d
		}
	}
	return ""
}

var tableName = regexp.MustCompile(`(?i)(?:^|/)engram/[^/]+-engram-([a-z0-9_]+)\.gguf(?:_file)?$`)

func engramPrecision(path string) string {
	if a := tableName.FindStringSubmatch(filepath.ToSlash(path)); a != nil {
		return strings.ToUpper(a[1])
	}
	return ""
}

func localTables(path string) []string {
	if !filepath.IsAbs(path) {
		return nil
	}
	dir := snapshotRoot(path)
	if dir == "" {
		dir = filepath.Dir(path)
	}
	dir = join(dir, "engram")
	if info, e := os.Lstat(dir); e != nil || !info.IsDir() {
		return nil
	}
	out := []string{}
	entries, _ := os.ReadDir(dir)
	for _, f := range entries {
		p := join(dir, f.Name())
		if !f.IsDir() && engramPrecision(p) != "" {
			out = append(out, p)
		}
	}
	return out
}

func engramPath(path, precision string) string {
	for _, p := range localTables(path) {
		if strings.EqualFold(engramPrecision(p), precision) {
			return p
		}
	}
	return ""
}

func (s *Service) removeEngram(r *http.Request, m M) (any, error) {
	if r.Method != "DELETE" || !validRepo(str(m, "repo_id")) {
		return nil, errors.New("删除目标无效")
	}
	targets := map[string]bool{}
	for _, w := range s.inventory() {
		if w.repo == str(m, "repo_id") && filepath.Dir(w.cache) == s.cache() {
			if p := engramPath(w.path, str(m, "precision")); p != "" {
				targets[p] = true
			}
		}
	}
	if len(targets) != 1 {
		return nil, errors.New("无法唯一确定要移除的表")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loading != nil {
		return nil, errors.New("模型加载中")
	}
	for _, srv := range s.models {
		if targets[srv.ple] {
			return nil, errors.New("请先卸载使用此表的模型")
		}
	}
	for path := range targets {
		return M{"deleted": true}, os.Remove(path)
	}
	return nil, errors.New("未找到独立表")
}

func modelWeightExt(name string) string {
	switch ext := strings.ToLower(filepath.Ext(name)); ext {
	case ".safetensors", ".bin", ".pt", ".pth", ".ckpt", ".h5", ".msgpack", ".npz", ".onnx", ".ot", ".ggml":
		return ext[1:]
	}
	return ""
}

func checkpointWeight(base, source, repo, cache string) (weight, bool) {
	w := weight{path: base, source: source, repo: repo, cache: cache}
	if cache != "" {
		snap := snapshotRoot(join(base, "config.json"))
		if snap != "" && snap != base {
			for _, name := range []string{"model_index.json", "modular_model_index.json"} {
				if st, err := os.Stat(join(snap, name)); err == nil && st.Mode().IsRegular() {
					return w, false
				}
			}
		}
	}
	files, _ := os.ReadDir(base)
	config, adapter, pipeline := false, false, false
	for _, f := range files {
		switch f.Name() {
		case "config.json":
			config = true
		case "adapter_config.json", "adapter_model.safetensors", "adapters.safetensors":
			adapter = true
		case "model_index.json", "modular_model_index.json":
			pipeline = true
		}
		if ext := modelWeightExt(f.Name()); ext != "" {
			if info, e := os.Stat(join(base, f.Name())); e == nil && info.Mode().IsRegular() {
				w.parts = append(w.parts, join(base, f.Name()))
				w.size += info.Size()
				w.updated = max(w.updated, info.ModTime().Unix())
				if w.format == "" || ext == "safetensors" {
					w.format = ext
				}
			}
		}
	}
	switch {
	case pipeline:
		// A Diffusers pipeline lives at the root. Component directories
		// are not separate cached models.
		w.format = "diffusers"
		filepath.WalkDir(base, func(p string, entry fs.DirEntry, err error) error {
			if err == nil && !entry.IsDir() && filepath.Dir(p) != base && modelWeightExt(p) != "" {
				if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
					w.size += info.Size()
					w.updated = max(w.updated, info.ModTime().Unix())
				}
			}
			return nil
		})
		if w.size == 0 {
			return w, false
		}
	case w.size == 0:
		return w, false
	case adapter:
		w.format = "adapter"
	case !config && cache == "":
		return w, false
	default:
		w.classifyCheckpoint(config)
	}
	return w, true
}
