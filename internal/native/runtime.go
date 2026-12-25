package native

import (
	"errors"
	"maps"
	"net/http"
	"path/filepath"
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
	if s.idle <= 0 || s.loading != nil {
		return
	}
	for _, srv := range s.models {
		if !srv.stopping && now.Sub(srv.lastUsed) >= s.idle && s.inUse(srv) == 0 {
			srv.stop()
		}
	}
}

func (s *Service) startIdle() {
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
			}
		}
	}()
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
		row["idle"] = max(0, int(time.Since(srv.lastUsed).Seconds()))
		row["stopping"] = srv.stopping
		row["api_id"] = srv.publicID()
		rows = append(rows, row)
	}
	out["models"] = rows
	return out, nil
}
