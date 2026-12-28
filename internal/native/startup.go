package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

const startupKey = "bq_startup_compute"

var warmModules = []string{"hardware", "text", "datasets", "media", "quantization"}

type startupState struct {
	sync.Mutex
	status            M
	started, finished int64
	stop              context.CancelFunc
	helper            chan struct{}
}

func startupFlags(raw M) (M, error) {
	out := M{}
	for _, name := range append(slices.Clone(warmModules), "helper") {
		v, ok := raw[name].(bool)
		if raw[name] != nil && !ok {
			return nil, errors.New("启动选项必须为开关")
		}
		out[name] = v
	}
	return out, nil
}
func warmSelection(flags M) []string {
	var names []string
	if os.Getenv("BQTRAIN_DISABLE_WARMUP") == "1" {
		return names
	}
	for _, k := range warmModules {
		if flags[k] == true ||
			k == "hardware" && (flags["text"] == true || flags["media"] == true || flags["quantization"] == true) ||
			k == "media" && flags["quantization"] == true {
			names = append(names, k)
		}
	}
	return names
}
func (s *Service) startupSettings(r *http.Request, m M) (any, error) {
	if s.member != nil || !s.owner() || location(r.Context()).Remote {
		return nil, noAccess
	}
	state := &s.startup
	s.settingsMu.Lock()
	flags, _ := startupFlags(obj(s.get(startupKey, nil)))
	if r.Method == "PUT" {
		next, err := startupFlags(m)
		if err == nil && next["helper"] == true && flags["helper"] != true && m["confirm_download"] != true {
			err = errors.New("请确认启动时下载辅助模型")
		}
		if err == nil {
			err = s.set(startupKey, next)
		}
		if err != nil {
			s.settingsMu.Unlock()
			return nil, err
		}
		flags = next
	}
	s.settingsMu.Unlock()
	switch r.Method {
	case "PUT", "GET":
	case "POST":
		switch m["action"] {
		case "prepare":
			if !s.startPreparation(flags) {
				return nil, errors.New("已有准备任务，或没有可执行的启动选项")
			}
		case "cancel":
			state.Lock()
			if state.stop != nil {
				state.stop()
			}
			state.Unlock()
		case "helper":
			if m["confirm_download"] != true {
				return nil, noAccess
			}
			if !s.startPreparation(M{"helper": true}) {
				return nil, errors.New("无法开始缓存辅助模型")
			}
		default:
			return nil, pass
		}
	default:
		return nil, pass
	}
	state.Lock()
	out := M{
		"settings": flags,
		"running":  state.stop != nil,
		"status":   maps.Clone(state.status),
		"started":  state.started,
		"finished": state.finished,
	}
	state.Unlock()
	out["warm_disabled"] = os.Getenv("BQTRAIN_DISABLE_WARMUP") == "1"
	out["helper_disabled"] = helperDisabled()
	out["helper_id"], out["helper_variant"] = helperModel, helperVariant
	out["configured"] = s.TrainingPython() != ""
	out["effective"] = warmSelection(flags)
	out["helper_ready"] = s.helperFile() != ""
	return out, nil
}
func (s *Service) startupPrepare() {
	if s.owner() && s.member == nil {
		opts, _ := startupFlags(obj(s.get(startupKey, nil)))
		s.startPreparation(opts)
	}
}

func (s *Service) startPreparation(flags M) bool {
	warm := warmSelection(flags)
	helper := flags["helper"] == true && !helperDisabled()
	if !helper && len(warm) == 0 || s.member != nil || !s.owner() {
		return false
	}
	st := &s.startup
	st.Lock()
	defer st.Unlock()
	if st.stop != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(s.ctx, 30*time.Minute)
	st.stop = cancel
	st.started, st.finished = now(), 0
	st.status = M{}
	for _, name := range warm {
		st.status[name] = "waiting"
	}
	if helper {
		st.status["helper"] = "waiting"
	}
	s.wg.Go(func() {
		defer cancel()
		defer func() {
			st.Lock()
			st.stop = nil
			st.finished = now()
			for k, v := range st.status {
				if v == "running" || v == "waiting" {
					if ctx.Err() != nil {
						st.status[k] = "cancelled"
					} else {
						st.status[k] = "failed"
					}
				}
			}
			st.Unlock()
		}()
		if len(warm) > 0 {
			s.warmDependencies(ctx, warm)
		}
		if helper && ctx.Err() == nil && s.owner() {
			st.report("helper", "running")
			if _, e := s.prepareHelper(ctx, true); e == nil {
				st.report("helper", "ready")
			}
		}
	})
	return true
}
func (st *startupState) report(key, status string) {
	st.Lock()
	defer st.Unlock()
	if st.status[key] != nil {
		st.status[key] = status
	}
}

// A short-lived, offline interpreter warms the file cache and checks real
// imports. Never reuse interpreter state in a training or inference job.
func (s *Service) warmDependencies(parent context.Context, modules []string) {
	py := s.TrainingPython()
	if py == "" {
		for _, name := range modules {
			s.startup.report(name, "missing")
		}
		return
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Minute)
	defer cancel()
	release, err := s.compute.reserve(ctx, "warmup", false, true, cancel)
	if err != nil {
		return
	}
	defer release()
	code, e := trainingWorker.ReadFile("worker/startup.py")
	if e != nil {
		return
	}
	cmd := exec.CommandContext(ctx, py, "-IBu", "-c", string(code))
	cmd.Dir = s.root
	cmd.Stdin = strings.NewReader(encode(modules))
	cmd.Env = append(
		workerEnvironment(py, s.root, s.cache(), s.endpoint()),
		"HF_HUB_OFFLINE=1",
		"HF_DATASETS_OFFLINE=1",
		"TRANSFORMERS_OFFLINE=1",
		"HF_HUB_DISABLE_IMPLICIT_TOKEN=1",
		"WANDB_MODE=disabled",
	)
	prepareMCP(cmd)
	cmd.WaitDelay = 3 * time.Second
	out, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return
	}
	scan := bufio.NewScanner(out)
	for scan.Scan() {
		value, ok := strings.CutPrefix(scan.Text(), "BQ_WARM\t")
		if !ok {
			continue
		}
		var row [2]string
		if json.Unmarshal([]byte(value), &row) == nil && slices.Contains(modules, row[0]) &&
			slices.Contains([]string{"running", "ready", "failed", "missing"}, row[1]) {
			s.startup.report(row[0], row[1])
		}
	}
	if scan.Err() != nil {
		cancel()
	}
	_ = cmd.Wait()
}
