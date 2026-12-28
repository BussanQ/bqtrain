package native

import (
	"context"
	"errors"
	"net/http"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

// Each launch takes one snapshot. Already-running ranks continue using the
// interpreter which launched them even when an installation finishes.
func (s *Service) TrainingPython() string {
	if s.member != nil {
		return s.member.host.TrainingPython()
	}
	if path := s.training.python.Load(); path != nil {
		return *path
	}
	return hostenv.Interpreter(s.root, hostenv.Config{Python: s.cfg.Python})
}
func (s *Service) trainingEnvironment(r *http.Request, m M) (any, error) {
	client := location(r.Context())
	if client.Remote || client.Desktop || s.SaveTraining == nil || !s.owner() || s.member != nil ||
		r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	switch r.Method {
	case "GET":
		h := &s.managed
		h.Lock()
		job := h.job
		if job.Engine != "training" {
			job = managedJob{State: job.State}
		} else {
			job.Log = append([]string{}, job.Log...)
		}
		h.Unlock()
		cfg, e := hostenv.Load(s.root)
		if e != nil {
			return nil, e
		}
		current := s.TrainingPython()
		return M{
			"plan":         hostenv.TrainingInstallPlan(s.root, current),
			"options":      hostenv.TrainingFlavors(),
			"uv":           hostenv.CanInstall(),
			"current":      current,
			"selected":     hostenv.Interpreter(s.root, cfg),
			"environments": hostenv.Environments(s.root),
			"job":          job,
		}, nil
	case "POST":
		if m["confirmed"] != true {
			return nil, noAccess
		}
		action, choice := str(m, "action"), str(m, "choice")
		if action != "install" && action != "activate" && action != "repair" {
			return nil, noAccess
		}
		if action == "repair" {
			choice = hostenv.TrainingInstallPlan(s.root, s.TrainingPython()).Repair
		}
		if action != "activate" {
			if _, e := hostenv.ResolveTrainingFlavor(choice); e != nil {
				return nil, e
			}
		}
		return s.runManaged("training", action, func(ctx context.Context, log engines.Progress) error {
			if s.busyWork() {
				return errors.New("当前有活跃任务，请在停止任务后切换训练环境")
			}
			// Freeze automatic interpreter resolution until switching is safe.
			before := s.TrainingPython()
			s.training.python.Store(&before)
			var target string
			if action != "activate" {
				e := hostenv.InstallAndSelect(
					ctx,
					s.root,
					choice,
					func(line string) { log("install", 0, 0, line) },
					func(python, flavor string) error {
						if !s.owner() {
							return noAccess
						}
						if err := ctx.Err(); err != nil {
							return err
						}
						target = python
						return s.SaveTraining(python, flavor)
					},
				)
				if e != nil {
					return e
				}
			} else {
				for _, item := range hostenv.Environments(s.root) {
					if item.ID == choice {
						target = item.Python
						break
					}
				}
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if target == "" || !s.owner() {
				return noAccess
			}
			flavor := hostenv.InstalledTrainingFlavor(target)
			if _, e := hostenv.ResolveTrainingFlavor(flavor); e != nil {
				return e
			}
			if action == "activate" {
				if e := s.SaveTraining(target, flavor); e != nil {
					return e
				}
			}
			match := flavor == s.training.device || flavor == "cuda128" && s.training.device == "cuda"
			if match && !s.busyWork() {
				s.training.python.Store(&target)
				log("ready", 0, 0, "已切换独立解释器，下一次计算将使用新环境")
			} else {
				log("restart", 0, 0, "已保存选择，计算设备发生变化或有任务启动。请重启独立 Go 服务后使用")
			}
			return nil
		})
	default:
		return nil, pass
	}
}
