package native

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type registeredName string

const (
	clientPolicyKey = "bq_api_client_policy"
	switchRegistry  = "bq_api_switch_models"
)

func (s *Service) clientPolicy(r *http.Request, m M) (M, error) {
	switch r.Method {
	case "PUT":
		origins, ok := m["origins"].([]any)
		if !ok || len(origins) > 64 {
			return nil, errors.New("请输入最多 64 个允许的浏览器来源")
		}
		allowed := []string{}
		for _, value := range origins {
			origin, ok := value.(string)
			u, e := url.Parse(origin)
			if !ok || e != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host ||
				strings.ContainsAny(origin, "* \t\r\n") ||
				(u.Scheme != "https" && !(u.Scheme == "http" && (net.ParseIP(u.Hostname()).IsLoopback() || u.Hostname() == "localhost"))) {
				return nil, errors.New("请填写完整 HTTPS 来源或回环 HTTP 来源，不能包含路径与通配符")
			}
			if !slices.Contains(allowed, origin) {
				allowed = append(allowed, origin)
			}
		}
		if m["keyless"] == true && m["confirm_keyless"] != true {
			return nil, errors.New("请确认允许本机无需密钥推理")
		}
		policy := M{
			"origins":      allowed,
			"keyless":      m["keyless"] == true,
			"auto_switch":  m["auto_switch"] == true,
			"managed_urls": m["managed_urls"] == true,
		}
		previous := obj(s.get(clientPolicyKey, nil))
		policy["keep_kv"] = m["keep_kv"] == true
		if policy["keep_kv"] == true && previous["keep_kv"] != true &&
			(s.member != nil || location(r.Context()).Remote || m["confirm_kv"] != true) {
			return nil, errors.New("请在服务本机确认保存对话缓存")
		}
		policy["idle_api_only"] = m["idle_api_only"] == true
		policy["all_local"] = m["all_local"] == true && m["auto_switch"] == true
		policy["download_gguf"] = m["download_gguf"] == true && m["auto_switch"] == true
		if policy["download_gguf"] == true && previous["download_gguf"] != true &&
			(m["confirm_download"] != true || location(r.Context()).Remote) {
			return nil, errors.New("请在服务本机明确允许使用模型密钥触发 GGUF 下载")
		}
		if e := updateVisualPolicy(r, m, policy, previous); e != nil {
			return nil, e
		}
		if e := s.set(clientPolicyKey, policy); e != nil {
			return nil, e
		}
		s.mu.Lock()
		s.idleAPIOnly = policy["idle_api_only"] == true
		s.slots.enabled.Store(policy["keep_kv"] == true)
		s.mu.Unlock()
		s.media.api.configure(policy)
		if policy["keep_kv"] != true && previous["keep_kv"] == true {
			if _, e := s.cleanSlots(true); e != nil {
				return nil, e
			}
		}
	case "POST":
		if m["action"] == "clear_slots" {
			if location(r.Context()).Remote || s.member != nil || m["confirmed"] != true {
				return nil, noAccess
			}
			if _, e := s.cleanSlots(true); e != nil {
				return nil, e
			}
			break
		}
		if m["action"] == "register" {
			if err := s.registerCandidate(m); err != nil {
				return nil, err
			}
			break
		}
		id := str(m, "id")
		all := obj(s.get(switchRegistry, nil))
		if m["remove"] == true {
			delete(all, id)
		} else {
			var record M
			s.mu.Lock()
			for _, srv := range s.models {
				if srv.stopping || srv.publicID() != id || srv.pid != num(m, "pid") {
					continue
				}
				record = M{"path": srv.file, "repo": srv.repo, "variant": srv.q, "engine": srv.engine, "name": srv.name, "context": srv.ctx}
			}
			s.mu.Unlock()
			if record == nil {
				return nil, errors.New("请刷新后重新选择已加载的模型")
			}
			stamp, e := modelFileStamp(str(record, "path"))
			if e != nil {
				return nil, e
			}
			record["stamp"] = stamp
			all[id] = record
		}
		if e := s.set(switchRegistry, all); e != nil {
			return nil, e
		}
	case "GET":
	default:
		return nil, pass
	}
	out := obj(s.get(clientPolicyKey, nil))
	if out["origins"] == nil {
		out["origins"] = []string{}
	}
	if size, e := s.cleanSlots(false); e == nil {
		out["kv_bytes"] = size
	}
	out["media_selections"] = s.media.api.status()
	out["models"] = obj(s.get(switchRegistry, nil))
	out["aliases"] = obj(s.get("bq_model_aliases", nil))
	if r.URL.Query().Get("candidates") == "true" {
		out["candidates"] = s.switchCandidates()
	}
	return out, nil
}

func modelFileStamp(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", noAccess
	}
	info, e := os.Stat(path)
	if e != nil {
		return "", e
	}
	if info.IsDir() {
		for _, name := range []string{"adapter_config.json", "config.json"} {
			if st, err := os.Stat(join(path, name)); err == nil && st.Mode().IsRegular() {
				return fmt.Sprintf(
					"%s:%d:%d:%d",
					name,
					info.ModTime().UnixNano(),
					st.Size(),
					st.ModTime().UnixNano(),
				), nil
			}
		}
		return "", errors.New("检查点缺少模型配置")
	}
	if !info.Mode().IsRegular() {
		return "", noAccess
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano()), nil
}

func (s *Service) apiSwitches() M {
	policy := obj(s.get(clientPolicyKey, nil))
	if policy["auto_switch"] != true {
		return nil
	}
	entries := obj(s.get(switchRegistry, nil))
	if policy["all_local"] == true {
		for _, candidate := range s.switchCandidates() {
			id := str(candidate, "id")
			if _, registered := entries[id]; registered {
				continue
			}
			candidate["overrides"] = M{}
			entries[id] = candidate
		}
	}
	return entries
}

func (s *Service) ensureAPIModel(r *http.Request, requested string, aliases M, g apiGrant) error {
	if g.preview || g.resident != nil || s.member != nil || aliases == nil {
		return nil
	}
	policy := obj(s.get(clientPolicyKey, nil))
	if policy["auto_switch"] != true {
		return nil
	}
	s.mu.Lock()
	for _, srv := range s.models {
		id := srv.publicID()
		if !srv.stopping && g.allowsModel(id, srv.repo) && (requested == id || requested == str(aliases, id)) {
			s.mu.Unlock()
			return nil
		}
	}
	s.mu.Unlock()
	id, err := resolveSwitch(s.apiSwitches(), aliases, requested, g)
	if err != nil {
		return err
	}
	if id == "" {
		if !downloadRequestAllowed(r, policy, g, requested) {
			return nil
		}
		return s.downloadForAPI(r, requested, aliases, g)
	}
	s.switchMu.Lock()
	defer s.switchMu.Unlock()
	s.mu.Lock()
	for _, srv := range s.models {
		if !srv.stopping && srv.publicID() == id {
			aliases[id] = requested
			s.mu.Unlock()
			return nil
		}
	}
	s.mu.Unlock()
	if r.Context().Err() != nil {
		return r.Context().Err()
	}
	// Re-read after the wait so removing an entry cancels a pending switch.
	item := obj(s.apiSwitches()[id])
	if len(item) == 0 || !g.allowsModel(id, str(item, "repo")) {
		return noAccess
	}
	path := str(item, "path")
	if stamp, e := modelFileStamp(path); e != nil || stamp != item["stamp"] {
		return errors.New("本机权重已变更，请重新授权自动加载")
	}
	opts := registeredOptions(item)
	_, err = s.inference(nil, apiLoadRequest(r), "inference/load", opts)
	if err == nil {
		aliases[id] = requested
	}
	return err
}

func (s *Service) apiOrigin(w http.ResponseWriter, r *http.Request) (allowed, keyless bool) {
	cfg := obj(s.get(clientPolicyKey, nil))
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true, r.Header.Get("Sec-Fetch-Mode") == "" && cfg["keyless"] == true &&
			len(r.Header.Values("Authorization")) == 0 &&
			len(r.Header.Values("X-Api-Key")) == 0 &&
			strings.HasPrefix(r.URL.Path, "/v1/")
	}
	if len(r.Header.Values("Origin")) != 1 || !slices.Contains(list(cfg["origins"]), any(origin)) {
		return false, false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Set("Vary", "Origin")
	w.Header().
		Set("Access-Control-Allow-Headers", "Authorization, X-Api-Key, Anthropic-Version, Anthropic-Beta, Content-Type, Accept, MCP-Protocol-Version, MCP-Session-Id")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	return true, false
}

// Only canonical repository names and known quantization syntax are valid
// for an authenticated machine request. No local paths, request-supplied
// environment, origin, headers, file list or arguments can reach the runner.
var apiQuant = regexp.MustCompile(`(?i)^(?:UD-|IQ-|QAT-)?(?:I?Q[0-9][A-Z0-9_]*|BF16|F(?:32|16)|MXFP4|NVFP4)$`)

func switchRepo(name string) (string, string) {
	repo, q, split := strings.Cut(name, ":")
	if !validRepo(repo) || split && (len(q) > 48 || !apiQuant.MatchString(q)) {
		return "", ""
	}
	return repo, strings.ToUpper(q)
}
func resolveSwitch(entries, aliases M, requested string, g apiGrant) (string, error) {
	repo, q := switchRepo(requested)
	found := ""
	for k, item := range entries {
		record := obj(item)
		if !g.allowsModel(k, str(record, "repo")) {
			continue
		}
		if requested == k || requested == str(aliases, k) {
			return k, nil
		}
		if repo != "" && record["repo"] == repo && (q == "" || q == str(record, "variant")) {
			if found != "" {
				return "", errors.New("请选择具体的量化版本或模型别名")
			}
			found = k
		}
	}
	return found, nil
}
func apiLoadRequest(r *http.Request) *http.Request {
	req, _ := http.NewRequestWithContext(r.Context(), http.MethodPost, "http://127.0.0.1/api/inference/load", nil)
	return req
}
func downloadRequestAllowed(r *http.Request, policy M, g apiGrant, name string) bool {
	repo, _ := switchRepo(name)
	if repo == "" || g.preview || g.resident != nil || policy["auto_switch"] != true || policy["download_gguf"] != true ||
		!g.allowsModel("", repo) {
		return false
	}
	_, ok := apiCredential(r)
	return ok && r.URL.Path != countPath
}

func (s *Service) downloadForAPI(r *http.Request, requested string, aliases M, g apiGrant) error {
	s.switchMu.Lock()
	defer s.switchMu.Unlock()
	if !downloadRequestAllowed(r, obj(s.get(clientPolicyKey, nil)), g, requested) || r.Context().Err() != nil {
		return noAccess
	}
	repo, q := switchRepo(requested)
	selectResident := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, v := range s.models {
			if v.repo == repo && v.engine == "llama.cpp" && !v.stopping && (v.q == q || q == "") &&
				g.allowsModel(v.publicID(), repo) {
				aliases[v.publicID()] = requested
				return true
			}
		}
		return false
	}
	if selectResident() {
		return nil
	}
	opts := M{
		"_registered":        registeredName(""),
		"model_path":         repo,
		"gguf_variant":       q,
		"engine":             "llama.cpp",
		"use_saved_settings": true,
		"require_idle":       true,
	}
	if _, err := s.inference(nil, apiLoadRequest(r), "inference/load", opts); err != nil {
		return err
	}
	if !selectResident() {
		return errors.New("下载的仓库没有可用的 GGUF 模型")
	}
	return nil
}
