package native

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/shirou/gopsutil/v4/mem"
)

const developerKey = "bq_developer"
const cpuVideoEnv = "BQTRAIN_VIDEO_ALLOW_CPU"
const localClaudeEnv = "BQTRAIN_CLAUDE_CODE"

type developerOptions struct {
	videoCPU, claudeDisabled atomic.Bool
}

func forcedFeature(name string) (bool, bool) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return false, false
	}
	value, err := strconv.ParseBool(raw)
	// A malformed override must never enable an experimental feature.
	return value && err == nil, true
}

func (s *Service) applyDeveloperOptions(p M) {
	cpu, claude := p["cpu_video"] == true, p["claude_enabled"] != false
	if v, fixed := forcedFeature(cpuVideoEnv); fixed {
		cpu = v
	}
	if v, fixed := forcedFeature(localClaudeEnv); fixed {
		claude = v
	}
	s.developer.videoCPU.Store(cpu)
	s.developer.claudeDisabled.Store(!claude)
}

func (s *Service) cpuVideoSettings() M {
	if s.member != nil {
		return s.member.host.cpuVideoSettings()
	}
	return M{
		"cpu_video":       s.developer.videoCPU.Load(),
		"needs_cpu_video": !isAccelerator(s.training.device) && s.training.device != "mlx",
		"device":          s.training.device,
	}
}

func (s *Service) videoPermission() (bool, error) {
	flags := s.cpuVideoSettings()
	if flags["cpu_video"] == true {
		return true, nil
	}
	if flags["needs_cpu_video"] == true {
		return false, errors.New("本机需要 CPU 生成视频，请由本机管理员在开发者模式中确认并开启")
	}
	return false, nil
}

func (s *Service) developerSettings(r *http.Request, m M) (any, error) {
	if s.member != nil || !s.owner() || location(r.Context()).Remote || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	if r.Method == "POST" {
		if m["action"] != "check_claude" || m["confirmed"] != true || s.developer.claudeDisabled.Load() {
			return nil, noAccess
		}
		ctx, release := s.agentContext(r.Context(), "claude_code")
		defer release()
		if s.developer.claudeDisabled.Load() {
			return nil, noAccess
		}
		return checkClaude(ctx)
	}
	_, cpuLocked := forcedFeature(cpuVideoEnv)
	_, claudeLocked := forcedFeature(localClaudeEnv)
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	switch r.Method {
	case "PUT":
		p := obj(s.get(developerKey, nil))
		changed := false
		for k, locked := range map[string]bool{"cpu_video": cpuLocked, "claude_enabled": claudeLocked} {
			if raw, ok := m[k]; ok {
				v, ok := raw.(bool)
				if locked || !ok {
					return nil, noAccess
				}
				if k == "cpu_video" && v && m["confirm_cpu"] != true {
					return nil, errors.New("开启前请确认 CPU 视频生成的耗时和内存风险")
				}
				p[k] = v
				changed = true
			}
		}
		if !changed {
			return nil, errors.New("请选择开发者选项")
		}
		if err := s.set(developerKey, p); err != nil {
			return nil, err
		}
		s.applyDeveloperOptions(p)
		if s.developer.claudeDisabled.Load() {
			s.revoke("claude_code")
		}
	case "GET":
	default:
		return nil, pass
	}
	out := s.cpuVideoSettings()
	out["cpu_locked"], out["claude_locked"] = cpuLocked, claudeLocked
	out["claude_enabled"] = !s.developer.claudeDisabled.Load()
	_, err := claudeExecutable()
	out["installed"] = err == nil
	if vm, e := mem.VirtualMemory(); e == nil {
		out["ram_bytes"] = vm.Total
	}
	return out, nil
}
