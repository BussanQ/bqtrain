package native

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"

	"bqtrain/internal/hostenv"
)

const llamaBackendKey = "bq_llama_backend"

func (s *Service) llamaRequest() (string, string) {
	fixed := strings.TrimSpace(os.Getenv("BQTRAIN_LLAMA_CPP_BACKEND"))
	if fixed != "" {
		return fixed, fixed
	}
	value, _ := s.get(llamaBackendKey, "auto").(string)
	if value == "" {
		value = "auto"
	}
	return value, ""
}

func llamaDevice(backend, device string) string {
	switch {
	case backend == "vulkan":
		return "Vulkan"
	case strings.HasPrefix(backend, "rocm"):
		return "ROCm"
	case strings.HasPrefix(backend, "sycl"):
		return "SYCL"
	case strings.HasPrefix(backend, "openvino"):
		return "OpenVINO"
	case strings.HasPrefix(backend, "opencl"):
		return "OpenCL"
	case backend == "metal" || backend == "" && device == "mlx":
		return "Metal"
	case backend == "" && device == "rocm":
		return "ROCm"
	case backend == "" && device == "xpu":
		return "SYCL"
	default:
		return "CUDA"
	}
}

// Backend discovery is passive by default, even while a release lookup is
// pending. A manual catalog request can inspect a different release source
// without changing the active source or the update-check preference.
func (s *Service) llamaBackends(r *http.Request, m M) (any, error) {
	if s.member != nil || !s.owner() {
		return nil, noAccess
	}
	dir, src := s.engineDir()
	requested, fixed := s.llamaRequest()
	installed := hostenv.LlamaBackend(dir)
	channel := hostenv.LlamaChannel(dir)
	if dir == "" && runtime.GOOS == "darwin" && runtime.GOARCH == "amd64" {
		channel = hostenv.LlamaOptimized
	}
	s.engineMu.Lock()
	release, alternative := s.latest, s.llamaPreview
	s.engineMu.Unlock()
	builds := release.Builds()
	if src == "selected" {
		builds = nil
	}
	switch r.Method {
	case "GET":
		source := r.URL.Query().Get("catalog")
		if source != "" && source != channel {
			if src == "selected" || r.URL.Query().Get("force_refresh") != "true" || fixed != "" {
				return nil, noAccess
			}
			var err error
			release, err = hostenv.LatestFor(r.Context(), source)
			if err != nil {
				return nil, err
			}
			s.engineMu.Lock()
			s.llamaPreview = release
			s.engineMu.Unlock()
			builds = release.Builds()
		}
		display := installed
		if display == "" && src == "private" {
			display = "cpu"
		}
		if requested == "cpu" {
			display = "cpu"
		}
		if display == "" {
			display = "auto"
		}
		actual := display
		if b, ok := hostenv.ChooseLlamaBuild(builds, "auto", s.training.device); ok {
			actual = b.ID
		}
		options := []M{}
		add := func(id, detected string, size int64, files []string) {
			options = append(
				options,
				M{
					"backend":             id,
					"available":           true,
					"applies_to_host":     true,
					"resolved_backend":    detected,
					"download_size_bytes": size,
					"files":               files,
				},
			)
		}
		if release.Tag == "" || release.Channel() == channel {
			add("auto", actual, 0, nil)
			add("cpu", "", 0, nil)
		}
		if len(builds) == 0 && installed != "" && installed != "cpu" {
			add(installed, "", 0, nil)
		}
		for _, b := range builds {
			if release.Channel() == channel && b.ID == "cpu" {
				continue
			}
			add(b.ID, "", b.Size, b.Names)
		}
		catalog := channel
		if release.Tag != "" {
			catalog = release.Channel()
		}
		return M{
			"backend":         display,
			"supported":       true,
			"custom":          src == "selected",
			"backend_request": requested,
			"env_backend":     fixed,
			"options":         options,
			"selection_applied": catalog == channel &&
				(requested == "auto" || requested == "cpu" || requested == installed),
			"channel": channel,
			"catalog": catalog,
			"version": release.Tag,
		}, nil
	case "POST":
		if fixed != "" {
			return nil, noAccess
		}
		choice := str(m, "backend")
		source := str(m, "catalog")
		if source == "" {
			source = channel
		}
		if source == channel && (choice == "cpu" || choice == "auto" || choice == installed && installed != "") {
			if choice == "" {
				return nil, noAccess
			}
			s.settingsMu.Lock()
			defer s.settingsMu.Unlock()
			s.mu.Lock()
			busy, reload := s.update["state"] == "running", len(s.models) > 0
			s.mu.Unlock()
			if busy {
				return nil, busyEngine
			}
			if e := s.set(llamaBackendKey, choice); e != nil {
				return nil, e
			}
			return M{
				"started": true,
				"job":     M{"state": "complete", "message": "重新加载模型后生效", "reload_required": reload},
			}, nil
		}
		if src == "selected" || m["confirmed"] != true {
			return nil, noAccess
		}
		if source != channel {
			release = alternative
		}
		if release.Tag == "" || source != release.Channel() || str(m, "version") != release.Tag {
			return nil, errors.New("引擎版本已改变，请刷新后确认")
		}
		build, ok := hostenv.ChooseLlamaBuild(release.Builds(), choice, s.training.device)
		if !ok || build.ID != choice {
			return nil, errors.New("不支持此后端")
		}
		return s.queueLlama(release.WithBuild(build), choice, "")
	}
	return nil, pass
}

func (s *Service) queueLlama(release hostenv.Release, requested, restore string) (M, error) {
	return s.runLlamaUpdate(s.ctx, release, requested, restore, nil, nil)
}

func (s *Service) runLlamaUpdate(
	parent context.Context,
	release hostenv.Release,
	requested, restore string,
	advance func(int64, int64),
	finished chan<- error,
) (M, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if !s.owner() || s.member != nil {
		return nil, noAccess
	}
	if _, src := hostenv.LlamaDir(s.root, s.llamaConfig()); src == "selected" {
		return nil, errors.New("请先切换为自动查找，再安装独立版本。指定目录不会被覆盖")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.update["state"] == "running" || s.closing {
		return nil, busyEngine
	}
	ctx, cancel := context.WithCancel(parent)
	s.cancelLlama = cancel
	id := randomID()
	s.update = M{"id": id, "state": "running", "message": "正在下载并验证 " + release.Tag, "progress": 0}
	if restore != "" {
		s.update["message"] = "正在恢复上一版引擎"
	}
	s.wg.Go(func() {
		defer cancel()
		var err error
		if finished != nil {
			defer func() { finished <- err }()
		}
		if restore != "" {
			err = hostenv.RollbackLlama(ctx, s.root, restore)
		} else {
			err = hostenv.DeployWithProgress(ctx, s.root, release, true, s.log, func(done, total int64) {
				s.mu.Lock()
				s.update = M{"id": id, "state": "running", "message": "正在下载并验证 " + release.Tag, "bytes_done": done, "bytes_total": total, "progress": datasetProgress(done, total, false)}
				s.mu.Unlock()
				if advance != nil {
					advance(done, total)
				}
			})
		}
		if err == nil {
			if requested != "" {
				err = s.set(llamaBackendKey, requested)
			}
			s.engineMu.Lock()
			s.versionDir, s.version = "", ""
			if restore == "" {
				s.latest = release
			} else {
				s.latest = hostenv.Release{}
			}
			s.llamaPreview = hostenv.Release{}
			s.engineMu.Unlock()
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.cancelLlama = nil
		if err == nil {
			s.update = M{
				"state":           "complete",
				"message":         "已启用 " + release.Tag,
				"reload_required": len(s.models) > 0,
				"progress":        1,
			}
		} else if errors.Is(err, context.Canceled) {
			s.update = M{"state": "cancelled", "message": "已取消"}
		} else {
			s.update = M{"state": "error", "error": err.Error()}
		}
	})
	return M{"started": true, "job": s.update}, nil
}
