package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

type managedState struct {
	store engines.Store
	sync.Mutex
	leases map[string]int
	job    managedJob
	cancel context.CancelFunc
}
type managedJob struct {
	ID      string   `json:"id"`
	Engine  string   `json:"engine"`
	Action  string   `json:"action"`
	Started int64    `json:"started"`
	State   string   `json:"state"`
	Phase   string   `json:"phase"`
	Done    int64    `json:"done"`
	Total   int64    `json:"total"`
	Log     []string `json:"log"`
	Error   string   `json:"error,omitempty"`
}

func (s *Service) engineStore() engines.Store {
	return s.managed.store
}
func (s *Service) initEngines() {
	s.managed.store = engines.Store{Root: s.root, Platform: engines.Host(s.training.device)}
}
func (s *Service) managedStatus(local bool) M {
	store := s.engineStore()
	h := &s.managed
	h.Lock()
	defer h.Unlock()
	items := []engines.Status{}
	for _, id := range append(engines.IDs(), engines.Audio, engines.Whisper) {
		items = append(items, store.Status(id))
	}
	used := []string{}
	for id, n := range h.leases {
		if n > 0 {
			used = append(used, id)
		}
	}
	job := h.job
	if local {
		job.Log = slices.Clone(job.Log)
	} else {
		job.Log = nil
		job.Error = ""
	}
	return M{
		"items":  items,
		"local":  local,
		"uv":     hostenv.CanInstall(),
		"wsl":    store.WSLReady(),
		"in_use": used,
		"job":    job,
		"device": store.Platform.Device,
		"cards":  s.training.cards,
	}
}

var busyEngine = errors.New("引擎正在使用或安装中，请先卸载模型或等待安装结束")

func (h *managedState) lease(id string) (func(), error) {
	h.Lock()
	defer h.Unlock()
	if h.cancel != nil &&
		(h.job.Engine == id || h.job.Engine == "wsl" || h.job.Engine == updateBundle && (id == engines.Audio || id == engines.Whisper)) {
		return nil, busyEngine
	}
	if h.leases == nil {
		h.leases = map[string]int{}
	}
	h.leases[id]++
	return sync.OnceFunc(func() { h.Lock(); h.leases[id]--; h.Unlock() }), nil
}
func (s *Service) managedHTTP(r *http.Request, m M) (any, error) {
	client := location(r.Context())
	if s.member != nil || !s.owner() || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	if r.Method == "GET" {
		return s.managedStatus(!client.Remote), nil
	}
	if client.Remote || r.Method != "POST" {
		return nil, noAccess
	}
	h := &s.managed
	id, action := str(m, "engine"), str(m, "action")
	if action == "cancel" {
		h.Lock()
		defer h.Unlock()
		if h.cancel == nil || str(m, "id") != h.job.ID {
			return nil, errors.New("任务已经结束，请刷新状态")
		}
		h.cancel()
		return M{"ok": true}, nil
	}
	store := s.engineStore()
	if m["confirmed"] != true {
		return nil, noAccess
	}
	if id == "wsl" && action == "setup" {
		if store.Platform.OS != "windows" || store.WSLReady() {
			return nil, noAccess
		}
	} else {
		if !engines.Managed(id) || !slices.Contains([]string{"install", "repair", "update", "rollback", "remove"}, action) {
			return nil, noAccess
		}
		spec := store.Status(id)
		if spec.Custom {
			return nil, noAccess
		}
		current := ""
		if spec.Current != nil {
			current = spec.Current.Dir
		}
		if str(m, "current") != current || str(m, "version") != spec.Version {
			return nil, errors.New("引擎版本已改变，请刷新后确认")
		}
		if action != "remove" {
			if spec.Reason != "" {
				return nil, errors.New(spec.Reason)
			}
			if action == "rollback" && spec.Previous == nil {
				return nil, errors.New("没有可恢复的版本")
			}
			if spec.WSL && !store.WSLReady() {
				return nil, errors.New("请先完成专属 WSL2 设置")
			}
		}
	}
	return s.runManaged(id, action, func(ctx context.Context, log engines.Progress) error {
		if id == "wsl" {
			return store.SetupWSL(ctx, log)
		}
		// Recheck once exclusive ownership has transferred to the job.
		x := store.Status(id)
		version := ""
		if x.Current != nil {
			version = x.Current.Dir
		}
		if version != str(m, "current") {
			return errors.New("引擎版本已改变，操作已中止")
		}
		return store.Apply(ctx, id, action, log)
	})
}

func (s *Service) runManaged(id, action string, apply func(context.Context, engines.Progress) error) (any, error) {
	h := &s.managed
	h.Lock()
	defer h.Unlock()
	if h.cancel != nil || h.leases[id] != 0 ||
		id == updateBundle && (h.leases[engines.Audio] > 0 || h.leases[engines.Whisper] > 0) ||
		id == "wsl" && (h.leases[engines.VLLM] > 0 || h.leases[engines.SGLang] > 0) {
		return nil, busyEngine
	}
	if s.ctx.Err() != nil {
		return nil, noAccess
	}
	ctx, cancel := context.WithTimeout(s.ctx, 2*time.Hour)
	h.cancel = cancel
	h.job = managedJob{
		ID:      randomID(),
		Engine:  id,
		Started: time.Now().UnixMilli(),
		State:   "running",
		Action:  action,
		Phase:   "prepare",
	}
	log := func(phase string, done, total int64, line string) {
		h.Lock()
		defer h.Unlock()
		h.job.Phase, h.job.Done, h.job.Total = phase, done, total
		if msg := hostenv.SafeLine(line); msg != "" && (len(h.job.Log) == 0 || msg != h.job.Log[len(h.job.Log)-1]) {
			if len(h.job.Log) >= 60 {
				h.job.Log = h.job.Log[1:]
			}
			h.job.Log = append(h.job.Log, msg)
		}
	}
	s.wg.Go(func() {
		defer cancel()
		err := apply(ctx, log)
		h.Lock()
		defer h.Unlock()
		h.cancel = nil
		switch {
		case err == nil:
			h.job.State = "completed"
		case errors.Is(ctx.Err(), context.Canceled):
			h.job.State = "cancelled"
		default:
			h.job.State = "failed"
			h.job.Error = hostenv.SafeLine(err.Error())
			if ctx.Err() == context.DeadlineExceeded {
				h.job.Error = fmt.Sprintf("安装 %s 超时，请检查网络后重试", id)
			}
		}
	})
	return h.job, nil
}
