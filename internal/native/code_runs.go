package native

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Only a previously approved Python/terminal invocation can outlive its
// foreground wait. It retains the same sandbox and absolute resource limits.
// The turn, the UI and later turns for the same provider can stop it.
type codeRun struct {
	id, thread, model, tool string
	started, ended          int64
	status, result, problem string
	cancel                  context.CancelFunc
	done                    chan struct{}
	detached                bool
}
type executeCode func(context.Context, toolSpec, M, int) (string, []M, error)

func codeModel(m M) string {
	return encode([]any{m["model"], m["provider_id"], m["external_model"], m["provider_version"]})
}
func backgroundSpec(m M) toolSpec {
	return toolSpec{
		name:        "background_task",
		display:     "后台代码任务",
		source:      "background",
		thread:      str(m, "thread_id"),
		revision:    codeModel(m),
		description: "Check or stop a background code task that was started in this chat. Use its returned id. Check can wait for up to 15 seconds.",
		schema: toolParameters(M{
			"id": toolString(80), "action": M{"type": "string", "enum": []any{"check", "stop"}},
			"wait_seconds": M{"type": "integer", "minimum": float64(0), "maximum": float64(15)},
		}, "id", "action"),
	}
}
func (job *codeRun) snapshot(output bool) M {
	result := M{"id": job.id, "tool": job.tool, "started": job.started, "ended": job.ended, "status": job.status}
	if output && job.ended != 0 {
		result["result"] = job.result
		result["error"] = job.problem
	}
	return result
}

func (h *agentHub) expireCode() {
	limit := now() - int64((30*time.Minute)/time.Millisecond)
	for key, job := range h.code {
		if job.ended != 0 && job.ended < limit {
			delete(h.code, key)
		}
	}
}
func (s *Service) codeRunning() bool {
	s.agent.Lock()
	defer s.agent.Unlock()
	for _, job := range s.agent.code {
		if job.ended == 0 {
			return true
		}
	}
	return false
}
func (s *Service) registerCode(job *codeRun) error {
	h := &s.agent
	h.Lock()
	defer h.Unlock()
	if h.code == nil {
		h.code = map[string]*codeRun{}
	}
	h.expireCode()
	active := 0
	var oldest *codeRun
	for _, other := range h.code {
		if other.ended != 0 {
			if oldest == nil || other.ended < oldest.ended {
				oldest = other
			}
			continue
		}
		active++
		if job.thread == other.thread {
			return errors.New("此对话已有运行中的代码任务，请先查看或停止任务")
		}
	}
	if active >= 4 {
		return errors.New("已有四个代码任务正在运行，请稍后重试")
	}
	if len(h.code) >= 64 && oldest != nil {
		delete(h.code, oldest.id)
	}
	h.code[job.id] = job
	return nil
}

func (s *Service) deferredCode(
	parent, waiting context.Context,
	m M,
	spec toolSpec,
	args M,
	budget int,
	run executeCode,
) (string, bool, error) {
	if !s.owner() || s.member != nil || !s.cfg.Tools || location(parent).Remote || m["background_tool_calls"] != true ||
		spec.source != "scratch" ||
		(spec.name != "python" && spec.name != "terminal") ||
		spec.remote != str(m, "thread_id") ||
		parent.Err() != nil ||
		waiting.Err() != nil {
		return "", false, noAccess
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		return "", false, noAccess
	}
	s.wg.Add(1)
	s.mu.Unlock()
	resources := []string{"sandbox", "threads/" + spec.remote}
	if id := str(m, "provider_id"); id != "" {
		resources = append(resources, "provider:"+id)
	}
	base, release := s.agentContext(s.ctx, resources...)
	ctx, stop := context.WithCancel(base)
	job := &codeRun{
		id:      "code-" + randomID(),
		thread:  spec.remote,
		model:   codeModel(m),
		tool:    spec.name,
		started: now(),
		status:  "running",
		cancel:  stop,
		done:    make(chan struct{}),
	}
	if e := s.registerCode(job); e != nil {
		stop()
		release()
		s.wg.Done()
		return "", false, e
	}
	var runErr error
	h := &s.agent
	go func() {
		defer s.wg.Done()
		defer release()
		defer stop()
		text, _, e := run(ctx, spec, args, budget)
		h.Lock()
		defer h.Unlock()
		job.ended = now()
		runErr = e
		switch {
		case ctx.Err() != nil:
			job.status = "cancelled"
			runErr = ctx.Err()
		case e != nil:
			job.status = "failed"
			job.problem = e.Error()
		default:
			job.status = "completed"
			job.result = text
		}
		close(job.done)
	}()
	select {
	case <-job.done:
	case <-waiting.Done():
	case <-parent.Done():
	}
	h.Lock()
	defer h.Unlock()
	if parent.Err() != nil || base.Err() != nil && job.ended == 0 || h.code[job.id] != job {
		stop()
		delete(h.code, job.id)
		return "", false, noAccess
	}
	if job.ended != 0 {
		delete(h.code, job.id)
		return job.result, false, runErr
	}
	if waiting.Err() != context.DeadlineExceeded {
		stop()
		delete(h.code, job.id)
		return "", false, noAccess
	}
	job.detached = true
	msg := job.snapshot(false)
	msg["hint"] = "The command is still running. Use background_task with this id to check its result or stop it."
	return encode(msg), true, nil
}

func (s *Service) codeState(ctx context.Context, thread, id, model, action string, seconds int) (M, error) {
	if !s.owner() || s.member != nil || (!s.cfg.Tools && action != "list") || location(ctx).Remote ||
		ctx.Value(limitedRemoteKey{}) == true ||
		ctx.Err() != nil ||
		!workspaceBaseName(thread) ||
		!scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	h := &s.agent
	h.Lock()
	defer h.Unlock()
	h.expireCode()
	if action == "list" && model == "" {
		list := []M{}
		for _, job := range h.code {
			if job.thread == thread && job.detached {
				list = append(list, job.snapshot(false))
			}
		}
		slices.SortFunc(list, func(a, b M) int { return num(b, "started") - num(a, "started") })
		return M{"jobs": list}, nil
	}
	job := h.code[id]
	if job == nil || job.thread != thread || !job.detached || model != "" && job.model != model {
		return nil, noAccess
	}
	switch action {
	case "stop":
		if job.ended == 0 {
			job.status = "stopping"
			job.cancel()
		}
	case "clear":
		if model != "" || job.ended == 0 {
			return nil, noAccess
		}
		delete(h.code, id)
		return M{"cleared": true}, nil
	case "check":
		if job.ended == 0 && seconds > 0 {
			h.Unlock()
			timer := time.NewTimer(time.Duration(min(seconds, 15)) * time.Second)
			select {
			case <-job.done:
			case <-ctx.Done():
			case <-timer.C:
			}
			timer.Stop()
			owner := s.owner()
			h.Lock()
			if ctx.Err() != nil || h.code[id] != job || !owner {
				return nil, noAccess
			}
		}
	default:
		return nil, noAccess
	}
	return job.snapshot(true), nil
}
func (s *Service) codeRunsHTTP(r *http.Request, thread string, m M) (any, error) {
	action, id := "list", r.URL.Query().Get("id")
	switch r.Method {
	case http.MethodGet:
		if id != "" {
			action = "check"
		}
	case http.MethodPost:
		action, id = str(m, "action"), str(m, "id")
		if m["confirmed"] != true || action != "stop" && action != "clear" {
			return nil, noAccess
		}
	default:
		return nil, noAccess
	}
	return s.codeState(r.Context(), thread, id, "", action, 0)
}
func (s *Service) backgroundTool(ctx context.Context, spec toolSpec, args M, budget int) (string, []M, error) {
	if spec.revision == "" {
		return "", nil, noAccess
	}
	state, e := s.codeState(
		ctx,
		spec.thread,
		str(args, "id"),
		spec.revision,
		str(args, "action"),
		num(args, "wait_seconds"),
	)
	if e != nil {
		return "", nil, e
	}
	return cutToolText(encode(state), budget, "…"), nil, nil
}
