package native

import (
	"context"
	"errors"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"bqtrain/internal/hostenv"
)

func (s *Service) engineDir() (string, string) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	return hostenv.LlamaDir(s.root, s.llamaConfig())
}

// Called with settingsMu held. Older installations can have an engine path
// in SQLite, with an explicit desktop selection taking precedence.
func (s *Service) llamaConfig() hostenv.Config {
	cfg := s.cfg
	if p, _ := s.get("custom_llama_cpp_path", "").(string); p != "" && cfg.LlamaDir == "" {
		cfg.LlamaDir = p
	}
	return cfg
}

func (s *Service) llamaPath(r *http.Request, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	if r.Method == "PUT" {
		path, ok := m["path"].(string)
		if _, provided := m["path"]; !provided || !ok && m["path"] != nil {
			return nil, errors.New("请指定 llama.cpp 目录")
		}
		path = strings.TrimSpace(path)
		if err := (hostenv.Config{LlamaDir: path}).Validate(); err != nil {
			return nil, err
		}
		s.mu.Lock()
		updating := s.update["state"] == "running"
		s.mu.Unlock()
		if updating {
			return nil, errors.New("正在安装 llama.cpp，请稍后更改路径")
		}
		if s.SaveLlamaDir != nil {
			if err := s.SaveLlamaDir(path); err != nil {
				return nil, err
			}
		}
		s.cfg.LlamaDir = path
		// The desktop file is authoritative. Retire the legacy fallback when
		// cleared, so a later restart cannot resurrect an old custom directory.
		if path == "" || s.SaveLlamaDir == nil {
			if err := s.set("custom_llama_cpp_path", path); err != nil {
				return nil, err
			}
		}
		s.engineMu.Lock()
		s.version = ""
		s.engineMu.Unlock()
	} else if r.Method != "GET" {
		return nil, noAccess
	}
	cfg := s.llamaConfig()
	dir, src := hostenv.LlamaDir(s.root, cfg)
	return M{"path": cfg.LlamaDir, "directory": dir, "source": src}, nil
}

type releaseCheck struct {
	done    chan struct{}
	force   bool
	next    *releaseCheck
	release hostenv.Release
	err     error
}

// One lookup per session, with an explicit refresh superseding an older
// automatic check. A cancelled HTTP waiter does not cancel other waiters.
func (s *Service) checkRelease(ctx context.Context, force bool) (hostenv.Release, error) {
	s.engineMu.Lock()
	op := s.releaseCheck
	if !force && op == nil && s.latest.Tag != "" {
		cached := s.latest
		s.engineMu.Unlock()
		return cached, nil
	}
	if op == nil || force && !op.force {
		newer := &releaseCheck{done: make(chan struct{}), force: force}
		if op != nil {
			op.next = newer
			close(op.done) // Move waiters to the refresh even if this lookup stalls.
		}
		op = newer
		s.releaseCheck = op
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			release, err := s.fetchLatest(s.ctx)
			s.engineMu.Lock()
			defer s.engineMu.Unlock()
			if op != s.releaseCheck {
				return
			}
			if err == nil {
				s.latest = release
			}
			s.releaseCheck = nil
			op.release, op.err = release, err
			close(op.done)
		}()
	}
	s.engineMu.Unlock()
	for wait := op; ; wait = wait.next {
		select {
		case <-ctx.Done():
			return hostenv.Release{}, ctx.Err()
		case <-wait.done:
			if wait.next == nil {
				return wait.release, wait.err
			}
		}
	}
}

func (s *Service) engine(r *http.Request, p string, m M) (any, error) {

	if !s.owner() {
		return nil, noAccess
	}
	if p == "llama/backend" {
		if r.Method == "POST" {
			choice := str(m, "backend")
			if choice != "auto" && choice != "cpu" {
				return nil, errors.New("不支持此后端")
			}
			if e := s.set("bq_llama_backend", choice); e != nil {
				return nil, e
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return M{"started": true, "job": M{"state": "complete", "message": "重新加载模型后生效", "reload_required": len(s.models) > 0}}, nil
		}
		choice := s.get("bq_llama_backend", "auto")
		backend := "cpu"
		if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
			backend = "metal"
		}
		options := []M{{"backend": "auto", "available": true, "applies_to_host": true, "resolved_backend": backend}, {"backend": "cpu", "available": true, "applies_to_host": true}}
		if choice == "cpu" {
			backend = "cpu"
		}
		return M{"backend": backend, "supported": true, "backend_request": choice, "selection_applied": true, "options": options}, nil
	}
	if p != "llama/update-status" && p != "llama/update" && p != "llama/update-changelog" {
		return nil, pass
	}
	if p == "llama/update" {
		if r.Method != "POST" {
			return nil, noAccess
		}
		if _, source := s.engineDir(); source == "selected" {
			return nil, errors.New("请先清空并保存自定义路径，指定目录不会被覆盖")
		}
	}
	var release hostenv.Release
	if p == "llama/update-status" && r.URL.Query().Get("local_only") == "true" {
		s.engineMu.Lock()
		release = s.latest
		s.engineMu.Unlock()
	} else {
		var e error
		release, e = s.checkRelease(r.Context(), r.URL.Query().Get("force_refresh") == "true")
		if e != nil {
			return nil, e
		}
	}

	if p == "llama/update-changelog" {
		return M{"changes": []M{{"summary": release.Notes}}, "release_url": release.URL}, nil
	}
	if p == "llama/update" {
		s.settingsMu.Lock()
		defer s.settingsMu.Unlock()
		if !s.owner() {
			return nil, noAccess
		}
		if _, src := hostenv.LlamaDir(s.root, s.llamaConfig()); src == "selected" {
			return nil, errors.New("请先切换为自动查找，再安装独立版本。指定目录不会被覆盖")
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.update["state"] == "running" {
			return nil, errors.New("正在更新")
		}
		s.update = M{"state": "running", "message": "正在下载并验证 " + release.Tag}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			e := hostenv.Deploy(s.ctx, s.root, release, true, s.log)
			s.mu.Lock()
			defer s.mu.Unlock()
			if e != nil {
				s.update = M{"state": "error", "error": e.Error()}
			} else {
				s.update = M{"state": "complete", "message": "已启用 " + release.Tag, "reload_required": len(s.models) > 0}
			}
		}()
		return M{"started": true, "job": s.update}, nil
	}
	dir, src := s.engineDir()
	if src == "selected" {
		if err := (hostenv.Config{LlamaDir: dir}).Validate(); err != nil {
			return nil, err
		}
	}
	s.engineMu.Lock()
	defer s.engineMu.Unlock()
	if s.versionDir != dir || s.version == "" || r.URL.Query().Get("force_refresh") == "true" {
		s.versionDir = dir
		s.version = ""
		if dir != "" {
			if b, e := os.ReadFile(join(dir, ".bq-version")); e == nil {
				s.version = strings.TrimSpace(string(b))
			} else {
				v, e := hostenv.LlamaVersion(r.Context(), dir)
				if e != nil {
					return nil, e
				}
				s.version = strings.TrimPrefix(v, "version: ")
				if match := regexp.MustCompile(`(?:build |^)([0-9]{4,})(?:[, ]|$)`).FindStringSubmatch(s.version); match != nil {
					s.version = "b" + match[1]
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	installed, _ := strconv.Atoi(strings.TrimPrefix(s.version, "b"))
	latest, _ := strconv.Atoi(strings.TrimPrefix(release.Tag, "b"))
	return M{
		"directory": dir, "source": src,
		"supported":         src != "selected",
		"installed_tag":     s.version,
		"latest_tag":        release.Tag,
		"update_available":  src != "selected" && latest > installed,
		"update_size_bytes": release.Asset.Size,
		"job":               s.update,
	}, nil
}
