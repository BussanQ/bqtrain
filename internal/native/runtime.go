package native

import (
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Caller holds Service.mu throughout selection, acquisition and retirement.
func (srv *server) stop() {
	srv.stopping = true
	srv.cancel()
}
func (s *Service) inUse(srv *server) int {
	n := 0
	for _, g := range s.active {
		if g.srv == srv {
			n++
		}
	}
	return n
}

func (s *Service) releaseGeneration(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g := s.active[id]; g != nil {
		g.srv.lastUsed = time.Now()
		delete(s.active, id)
	}
}

func (s *Service) expireIdle(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loading != nil {
		return
	}
	for _, srv := range s.models {
		if s.idleAPIOnly && !srv.apiLoaded {
			continue
		}
		maxIdle := s.idle
		if srv.idleAfter != nil {
			maxIdle = *srv.idleAfter
		}
		if !srv.stopping && maxIdle > 0 && now.Sub(srv.lastUsed) >= maxIdle && s.inUse(srv) == 0 {
			s.retireWithSlots(srv)
		}
	}
}

func (s *Service) startIdle() {
	policy := obj(s.get(clientPolicyKey, nil))
	s.idleAPIOnly = policy["idle_api_only"] == true
	s.media.api.configure(policy)
	s.slots.enabled.Store(policy["keep_kv"] == true && s.member == nil)
	_, _ = s.cleanSlots(false)
	n := num(obj(s.get("bq_runtime", nil)), "idle_seconds")
	if n > 0 && n <= 604800 {
		s.idle = time.Duration(n) * time.Second
	}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-ticker.C:
				s.expireIdle(now)
				s.media.api.expire(now)
			}
		}
	}()
}

var modelAlias = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,95}$`)
var stableModelSuffix = regexp.MustCompile(`-[0-9a-fA-F]{12}$`)

// Aliases are cosmetic. Key grants always bind to the stable public model ID,
// even after a rename or when an alias is reassigned to another model.
func (s *Service) setModelAlias(m M) error {
	id, alias := str(m, "id"), strings.TrimSpace(str(m, "alias"))
	if _, ok := m["alias"].(string); !ok || id == "" ||
		alias != "" && (!modelAlias.MatchString(alias) || stableModelSuffix.MatchString(alias)) {
		return errors.New("别名限 1 至 96 个英文字母、数字、下划线、点或短横线，不能与系统模型 ID 冲突")
	}
	all := obj(s.get("bq_model_aliases", nil))
	if alias == "" {
		delete(all, id)
	} else {
		s.mu.Lock()
		found := false
		for _, srv := range s.models {
			if !srv.stopping && srv.publicID() == id {
				found = true
			}
		}
		s.mu.Unlock()
		if !found && obj(s.get(switchRegistry, nil))[id] == nil {
			return errors.New("请先加载或登记指定模型")
		}
		if e := setAlias(all, id, alias); e != nil {
			return e
		}
	}
	return s.set("bq_model_aliases", all)
}

func (s *Service) runtimeSettings(r *http.Request, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	out := M{}
	switch r.Method {
	case "PUT", "PATCH":
		cfg := obj(s.get("bq_runtime", nil))
		if r.Method == "PATCH" {
			if _, ok := m["idle_seconds"]; !ok {
				m["idle_seconds"] = float64(num(cfg, "idle_seconds"))
			}
			if _, ok := m["python"]; !ok {
				m["python"] = str(cfg, "python")
			}
		}
		if _, ok := m["python"].(string); m["python"] != nil && !ok {
			return nil, errors.New("无效的 Python 路径")
		}
		py := str(m, "python")
		n := num(m, "idle_seconds")
		if py != "" && !filepath.IsAbs(py) || m["idle_seconds"] != float64(n) || n < 0 || n > 604800 {
			return nil, errors.New("请输入 Python 绝对路径及 0 至 604800 之间的整数秒数")
		}
		if m["splash_auto"] == true {
			delete(cfg, "splash")
		} else if value, ok := m["splash"]; ok {
			path, valid := value.(string)
			if !valid || path != "" && (!filepath.IsAbs(path) || filepath.Base(path) != "splash") {
				return nil, errors.New("请填写 splash 可执行文件的绝对路径")
			}
			cfg["splash"] = path
		}
		cfg["python"], cfg["idle_seconds"] = py, n
		if err := s.set("bq_runtime", cfg); err != nil {
			return nil, err
		}
		s.mu.Lock()
		s.idle = time.Duration(n) * time.Second
		s.mu.Unlock()
	case "POST":
		switch str(m, "action") {
		case "alias":
			if e := s.setModelAlias(m); e != nil {
				return nil, e
			}
		case "probe_splash":
			// Probe below, returning the same fields as the initial settings read.
		case "probe":
			version, err := probeMLX(r.Context(), s.mlxPython())
			if err != nil {
				return nil, err
			}
			out["version"] = version
		case "enable":
			port := num(m, "port")
			if m["authorize"] != true || (port != 0 && port < 1024) || port > 65535 || m["port"] != float64(port) {
				return nil, errors.New("请确认授权，并指定 0 或 1024 至 65535 的端口")
			}
			key, err := s.startAPI(port)
			if err != nil {
				return nil, err
			}
			out["key"] = key
		case "disable":
			s.stopAPI()
		default:
			return nil, errors.New("未知操作")
		}
	case "GET":
	default:
		return nil, errors.New("不支持的操作")
	}
	if r.Method != "GET" || r.URL.Query().Get("residents_only") != "true" {
		env, err := s.splashEnvironment(r.Context(), r.Method != "POST" || m["action"] == "probe_splash")
		maps.Copy(out, env)
		if err != nil {
			if !s.owner() {
				return nil, noAccess
			}
			if m["action"] == "probe_splash" {
				return nil, err
			}
			out["splash_reason"] = err.Error()
		}
	}
	out["aliases"] = obj(s.get("bq_model_aliases", nil))
	out["python"] = s.mlxPython()
	if err := checkPython(str(out, "python")); err != nil {
		out["reason"] = err.Error()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.public != nil {
		out["url"] = "http://" + s.public.Addr + "/v1"
	}
	out["idle_seconds"] = int(s.idle / time.Second)
	rows := []M{}
	for _, srv := range s.models {
		row := srv.row()
		row["active"] = s.inUse(srv)
		row["api_loaded"] = srv.apiLoaded
		row["idle"] = max(0, int(time.Since(srv.lastUsed).Seconds()))
		row["stopping"] = srv.stopping
		row["api_id"] = srv.publicID()
		if srv.idleAfter != nil {
			row["idleSeconds"] = int(srv.idleAfter.Seconds())
		}
		if len(srv.adapters) > 0 {
			row["adapters"] = slices.Clone(srv.adapters)
			row["adapterVersion"] = srv.adapterVersion
		}
		rows = append(rows, row)
	}
	out["models"] = rows
	return out, nil
}
