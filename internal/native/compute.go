package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/mem"
)

// One coordinator per host, including all member workspaces. A waiting
// exclusive job stops new readers from jumping ahead of it. No component
// mutex is held while waiting for another process to finish.
type computePool struct {
	sync.Mutex
	active  []*reservation
	pending []*reservation
	changed chan struct{}
}

type reservation struct {
	id, kind  string
	exclusive bool
	since     int64
	cancel    context.CancelFunc
}

func (p *computePool) signal() {
	if p.changed != nil {
		close(p.changed)
	}
	p.changed = make(chan struct{})
}
func (p *computePool) available(x *reservation) bool {
	return len(p.active) == 0 || !x.exclusive && !p.active[0].exclusive
}

func (p *computePool) reserve(
	ctx context.Context,
	kind string,
	exclusive, wait bool,
	cancel context.CancelFunc,
) (func(), error) {
	if p == nil {
		return func() {}, nil
	}
	x := &reservation{id: randomID(), kind: kind, exclusive: exclusive, since: now(), cancel: cancel}
	p.Lock()
	defer p.Unlock()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if !wait && (len(p.pending) != 0 || !p.available(x)) {
		return nil, errors.New("计算资源已保留给排队中的本机任务，请稍后重试")
	}
	p.pending = append(p.pending, x)
	if p.changed == nil {
		p.changed = make(chan struct{})
	}
	for p.pending[0] != x || !p.available(x) {
		changed := p.changed
		p.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
		}
		p.Lock()
		if e := ctx.Err(); e != nil {
			if i := slices.Index(p.pending, x); i >= 0 {
				p.pending = slices.Delete(p.pending, i, i+1)
			}
			p.signal()
			return nil, e
		}
	}
	p.pending = slices.Delete(p.pending, 0, 1)
	p.active = append(p.active, x)
	p.signal()
	return sync.OnceFunc(func() {
		p.Lock()
		defer p.Unlock()
		if i := slices.Index(p.active, x); i >= 0 {
			p.active = slices.Delete(p.active, i, i+1)
		}
		p.signal()
	}), nil
}

func (p *computePool) cancelJob(id string) error {
	p.Lock()
	for _, list := range [][]*reservation{p.pending, p.active} {
		for _, x := range list {
			if x.id == id && x.cancel != nil {
				p.Unlock()
				x.cancel()
				return nil
			}
		}
	}
	p.Unlock()
	return errors.New("任务已结束或需要在原页面取消")
}

func (p *computePool) snapshot() []M {
	p.Lock()
	defer p.Unlock()
	result := []M{}
	for index, list := range [][]*reservation{p.active, p.pending} {
		for _, x := range list {
			result = append(
				result,
				M{
					"id":          x.id,
					"kind":        x.kind,
					"queued":      index == 1,
					"since":       x.since,
					"exclusive":   x.exclusive,
					"cancellable": x.cancel != nil,
				},
			)
		}
	}
	return result
}

type reservedBody struct {
	io.ReadCloser
	release func()
}

func (b *reservedBody) Close() error { defer b.release(); return b.ReadCloser.Close() }

func (s *Service) computeHost() *Service {
	if s.member != nil {
		return s.member.host
	}
	return s
}

func (s *Service) resourcePlan(m M) M {
	host := s.computeHost()
	jobs := host.compute.snapshot()
	if s.member != nil {
		// Resource sharing must not expose other accounts’ requests or PIDs.
		host = s
		jobs = []M{}
		m = M{}
	}
	residents := []M{}
	var reclaim int64
	host.mu.Lock()
	for _, srv := range host.models {
		if srv.stopping {
			continue
		}
		active := host.inUse(srv)
		if s.member != nil {
			continue
		}
		if active == 0 {
			reclaim += srv.estimated
		}
		residents = append(
			residents,
			M{"id": srv.publicID(), "pid": srv.pid, "engine": srv.engine, "active": active, "bytes": srv.estimated},
		)
	}
	loading := host.loading != nil
	host.mu.Unlock()
	out := M{
		"jobs":          jobs,
		"resident":      residents,
		"reclaim_bytes": reclaim,
		"loading":       loading,
		"encoder":       host.encoderID(),
	}
	if vm, err := mem.VirtualMemory(); err == nil {
		out["available_bytes"] = vm.Available
		out["total_bytes"] = vm.Total
	}
	id := str(m, "model_name")
	if id == "" {
		id = str(m, "base_model")
	}
	if filepath.IsAbs(id) {
		if weight, ok := checkpointWeight(id, "custom", "", ""); ok {
			out["weight_bytes"] = weight.size
		}
	}
	return out
}

func (s *Service) resourceHTTP(r *http.Request, path string, m M) (any, error) {
	switch r.Method + " " + path {
	case "GET resources", "POST resources/plan":
		return s.resourcePlan(m), nil
	case "POST resources/cancel":
		if e := s.compute.cancelJob(str(m, "id")); e != nil {
			return nil, e
		}
		return M{"cancelled": true}, nil
	}
	return nil, pass
}

// Only retire the exact processes approved by the owner, and only when
// idle. A changed model, PID or in-flight generation invalidates the plan.
func (s *Service) retireIdle(ctx context.Context, requested any) error {
	if requested == nil {
		return nil
	}
	if s.member != nil {
		return noAccess
	}
	approved, ok := requested.([]any)
	if !ok {
		return errors.New("无效的模型释放计划")
	}
	s.mu.Lock()
	var selected []*server
	for _, row := range approved {
		id, pid := str(obj(row), "id"), num(obj(row), "pid")
		found := false
		for _, srv := range s.models {
			if srv.publicID() != id || srv.pid != pid || srv.stopping {
				continue
			}
			if s.inUse(srv) > 0 || srv.cancel == nil || srv.done == nil || slices.Contains(selected, srv) {
				s.mu.Unlock()
				return fmt.Errorf("模型 %s 正在使用或授权失效，请重新确认", id)
			}
			selected = append(selected, srv)
			found = true
			break
		}
		if !found {
			s.mu.Unlock()
			return errors.New("待卸载模型已经变化，请刷新后重试")
		}
	}
	for _, srv := range selected {
		srv.stop()
	}
	s.mu.Unlock()
	timer := time.NewTimer(45 * time.Second)
	defer timer.Stop()
	for _, srv := range selected {
		select {
		case <-srv.done:
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return errors.New("等待模型释放超时")
		}
	}
	return nil
}

func (s *Service) trainingLease(ctx context.Context, j *trainingJob, m M) (func(), error) {
	t := &s.training
	t.Lock()
	j.phase = "queued"
	j.message = "等待已提交的计算任务完成"
	j.signal()
	t.Unlock()
	cancel := func() {
		t.Lock()
		defer t.Unlock()
		if j.active {
			_ = j.stop(false)
		}
	}
	kind := "train"
	if j.media {
		kind = "diffusion"
	}
	release, err := s.compute.reserve(ctx, kind, true, true, cancel)
	if err != nil {
		return nil, err
	}
	if err = s.retireIdle(ctx, m["release_models"]); err != nil {
		release()
		return nil, err
	}
	t.Lock()
	j.phase = "preparing"
	j.message = "正在准备训练环境"
	j.signal()
	t.Unlock()
	return release, nil
}
