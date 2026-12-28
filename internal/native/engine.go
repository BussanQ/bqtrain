package native

import (
	"context"
	"errors"
	"net/http"
	"os"
	"regexp"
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
	switch p {
	case "llama/backend":
		return s.llamaBackends(r, m)
	case "llama/update/cancel":
		if r.Method != "POST" || s.member != nil {
			return nil, noAccess
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cancelLlama == nil || str(s.update, "id") != str(m, "id") {
			return nil, errors.New("任务已经结束，请刷新状态")
		}
		s.cancelLlama()
		return M{"cancelled": true}, nil
	case "llama/rollback":
		if r.Method != "POST" || s.member != nil || m["confirmed"] != true {
			return nil, noAccess
		}
		item := hostenv.PreviousLlama(s.root)
		if item == nil || str(m, "id") != item.ID {
			return nil, errors.New("没有可恢复的版本")
		}
		return s.queueLlama(hostenv.Release{Tag: item.Tag}, "auto", item.ID)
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
	requested, _ := s.llamaRequest()
	builds := release.Builds()
	compatible := true
	if len(builds) > 0 {
		if chosen, ok := hostenv.ChooseLlamaBuild(builds, requested, s.training.device); ok {
			release = release.WithBuild(chosen)
		} else {
			compatible = false
		}
	} else if requested != "auto" && requested != "cpu" && requested != release.Backend && release.Tag != "" {
		compatible = false
	}
	if p == "llama/update" {
		if expected := str(m, "version"); expected != "" && expected != release.Tag {
			return nil, errors.New("引擎版本已改变，请刷新后确认")
		}
		if !compatible || release.Asset.URL == "" {
			return nil, errors.New("当前版本没有所选后端的完整安装包")
		}
		return s.queueLlama(release, "", "")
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
	audio, whisper := s.speechReleases()
	from := hostenv.LlamaBackend(dir)
	newer := hasNewerLlama(s.version, release.Tag)
	migration := compatible && src == "private" && release.Backend != "" && requested != "cpu" && from != "" &&
		from != release.Backend
	var prior *hostenv.LlamaInstall
	if src == "private" {
		prior = hostenv.PreviousLlama(s.root)
	}
	return M{
		"directory": dir, "source": src, "audio": audio, "whisper": whisper,
		"supported":                   src != "selected" && compatible,
		"backend_migration_available": migration, "from_backend": from, "to_backend": release.Backend, "previous": prior,
		"installed_tag":     s.version,
		"latest_tag":        release.Tag,
		"update_available":  src != "selected" && newer && compatible,
		"update_size_bytes": release.Size(),
		"job":               s.update,
	}, nil
}
func hasNewerLlama(installed, latest string) bool {
	if latest == "" || latest == installed {
		return false
	}
	number := func(tag string) int {
		v, _, _ := strings.Cut(strings.TrimPrefix(tag, "b"), "-")
		n, _ := strconv.Atoi(v)
		return n
	}
	now, next := number(installed), number(latest)
	return next > now ||
		next > 0 && next == now && strings.Contains(latest, "-mix-") && strings.Contains(installed, "-mix-")
}
