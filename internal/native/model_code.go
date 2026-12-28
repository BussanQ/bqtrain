package native

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// A grant exists only in the host process. Neither training presets nor the
// untyped worker payload can reconstruct a codeReview pointer.
type codeReview struct {
	Source   string            `json:"source"`
	Revision string            `json:"revision"`
	Files    map[string]string `json:"files"`
	Endpoint string            `json:"endpoint"`
	expires  time.Time
	allowed  bool
}
type codeReviews struct {
	sync.Mutex
	entries map[string]*codeReview
}

var errReview = errors.New("自定义代码尚未授权、授权过期或内容已变化，请重新检查此版本")
var errMissingReview = errors.New("需要可读取的模型脚本和配置文件，且不能引用其他仓库的实现")

func reviewFile(name string) bool {
	name = strings.ToLower(name)
	return strings.HasSuffix(name, ".py") || strings.HasSuffix(name, "config.json") || name == "model_index.json" ||
		name == "modular_model_index.json" ||
		name == "modules.json" ||
		name == "special_tokens_map.json"
}
func reviewUnsafe(name string) bool {
	return slices.Contains([]string{".so", ".dll", ".pyd", ".dylib", ".pyc", ".exe"}, strings.ToLower(filepath.Ext(name)))
}
func (s *Service) inspectModelCode(r *http.Request, source string) (M, error) {
	if s.member != nil || r.Method != "POST" {
		return nil, noAccess
	}
	review := &codeReview{Source: source, Files: map[string]string{}, expires: time.Now().Add(time.Hour)}
	findings := []M{}
	required, script := false, false
	total := 0
	var blocked []string
	add := func(name string, body io.ReadCloser) error {
		defer body.Close()
		raw, e := io.ReadAll(io.LimitReader(body, 4<<20+1))
		total += len(raw)
		if e != nil || len(raw) > 4<<20 || total > 16<<20 || len(review.Files) >= 128 {
			return errors.New("模型脚本或配置过大，无法完整检查")
		}
		hash := fmt.Sprintf("%x", sha256.Sum256(raw))
		review.Files[name] = hash
		if strings.HasSuffix(name, ".py") {
			script = true
			if name == "pipeline_moss_image.py" {
				required = true
			}
			findings = append(findings, M{"file": name, "sha256": hash, "bytes": len(raw)})
		} else if strings.HasSuffix(name, "config.json") {
			var cfg M
			if json.Unmarshal(raw, &cfg) != nil {
				return errors.New("模型配置文件无法读取")
			}
			for _, key := range []string{"auto_map", "custom_pipelines"} {
				if cfg[key] == nil || encode(cfg[key]) == "{}" {
					continue
				}
				required = true
				if strings.Contains(encode(cfg[key]), "--") || strings.Contains(encode(cfg[key]), "/") || strings.Contains(encode(cfg[key]), "\\") {
					blocked = append(blocked, name)
				}
			}
		}
		return nil
	}
	if filepath.IsAbs(source) {
		dir, err := os.OpenRoot(source)
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		visited := 0
		err = fs.WalkDir(dir.FS(), ".", func(name string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if ctxErr := r.Context().Err(); ctxErr != nil {
				return ctxErr
			}
			visited++
			if visited > 8192 {
				return errors.New("模型目录文件过多，请选择单个模型版本")
			}
			if name == "." {
				return nil
			}
			if d.IsDir() {
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "__pycache__" {
					return fs.SkipDir
				}
				return nil
			}
			if reviewUnsafe(name) {
				blocked = append(blocked, name)
			}
			if !reviewFile(name) {
				return nil
			}
			if !safeFile(name) {
				return errMissingReview
			}
			f, e := dir.Open(filepath.FromSlash(name))
			if e != nil {
				return e
			}
			if st, e := f.Stat(); e != nil || !st.Mode().IsRegular() {
				f.Close()
				return errMissingReview
			}
			return add(name, f)
		})
		if err != nil {
			return nil, err
		}
	} else {
		origin, e := s.trainingHubOrigin(r, source, false)
		if e != nil {
			return nil, e
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		index, e := origin.manifest(ctx)
		if e != nil {
			return nil, e
		}
		if !revision.MatchString(index.SHA) {
			return nil, errors.New("无法固定模型版本，请先下载至本机")
		}
		review.Revision, review.Endpoint = index.SHA, origin.endpoint
		for _, f := range index.Siblings {
			if reviewUnsafe(f.Name) {
				blocked = append(blocked, f.Name)
			}
			if !reviewFile(f.Name) {
				continue
			}
			if !safeFile(f.Name) {
				return nil, errMissingReview
			}
			res, e := origin.open(ctx, index.SHA, f.Name, 0)
			if e != nil {
				return nil, e
			}
			if res.StatusCode != 200 {
				res.Body.Close()
				return nil, errMissingReview
			}
			if e = add(f.Name, res.Body); e != nil {
				return nil, e
			}
		}
	}
	report := M{
		"requires_trust_remote_code": required,
		"revision":                   review.Revision,
		"findings":                   findings,
		"unsafe_files":               blocked,
		"approvable":                 false,
		"security_blocked":           false,
	}
	if !required {
		return report, nil
	}
	if len(blocked) > 0 || !script {
		report["security_blocked"] = true
		report["reason"] = errMissingReview.Error()
		report["max_severity"] = "阻止"
		return report, nil
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(encode(review))))
	report["fingerprint"] = fingerprint
	report["approvable"] = true
	report["reason"] = "此版本请求执行模型仓库提供的 Python 代码。文件指纹校验不代表代码可信。"
	report["max_severity"] = "需要授权"
	c := &s.reviews
	c.Lock()
	defer c.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]*codeReview)
	}
	for k, v := range c.entries {
		if !time.Now().Before(v.expires) {
			delete(c.entries, k)
		}
	}
	if len(c.entries) >= 96 {
		return nil, errors.New("检查记录过多，请撤销不再需要的授权")
	}
	c.entries[fingerprint] = review
	return report, nil
}

func (s *Service) authorizeCode(r *http.Request, m M) (M, error) {
	key := str(m, "fingerprint")
	c := &s.reviews
	c.Lock()
	defer c.Unlock()
	review := c.entries[key]
	if r.Method == "DELETE" {
		delete(c.entries, key)
		return M{"revoked": true}, nil
	}
	if r.Method != "POST" || m["confirm"] != true || review == nil || !time.Now().Before(review.expires) ||
		s.member != nil {
		return nil, errReview
	}
	review.allowed = true
	return M{"fingerprint": key, "expiresAt": review.expires.UnixMilli()}, nil
}

func (s *Service) checkCode(opts M, source string) error {
	delete(opts, "_code_review")
	if opts["trust_remote_code"] != true {
		if _, set := opts["trust_remote_code"]; set && opts["trust_remote_code"] != false &&
			opts["trust_remote_code"] != nil {
			return errReview
		}
		return nil
	}
	if source == "" || s.member != nil || opts["is_decision"] == true ||
		opts["gguf_variant"] != "" && str(opts, "gguf_variant") != "" {
		return errReview
	}
	key := str(opts, "approved_remote_code_fingerprint")
	c := &s.reviews
	c.Lock()
	defer c.Unlock()
	grant := c.entries[key]
	if grant == nil || !grant.allowed || grant.Source != source || !time.Now().Before(grant.expires) {
		return errReview
	}
	opts["_code_review"] = grant
	return nil
}

func (s *Service) workerReview(op string, payload M, endpoint string) (*codeReview, error) {
	if op != "train" && op != "preview" && op != "export" && op != "diffusion" && op != "render" {
		return nil, nil
	}
	opts := payload
	source := str(payload, "model_local_path")
	if source == "" {
		source = str(payload, "model_name")
	}
	if op == "diffusion" || op == "render" {
		source = str(payload, "base_model")
	}
	if op == "export" {
		opts = obj(obj(payload["options"])["_load"])
		source = str(payload, "source")
	}
	grant, ok := opts["_code_review"].(*codeReview)
	if !ok {
		if opts["trust_remote_code"] == true {
			return nil, errReview
		}
		return nil, nil
	}
	c := &s.reviews
	c.Lock()
	defer c.Unlock()
	if grant.Source != source || grant.Endpoint != "" && grant.Endpoint != endpoint || !time.Now().Before(grant.expires) {
		return nil, errReview
	}
	for _, record := range c.entries {
		if record == grant && record.allowed {
			return grant, nil
		}
	}
	return nil, errReview
}

func (s *Service) trainingCode(m M) error {
	source := str(m, "model_local_path")
	if source == "" {
		source = str(m, "model_name")
	}
	if gguf(source) && m["trust_remote_code"] == true {
		return errReview
	}
	return s.checkCode(m, source)
}
