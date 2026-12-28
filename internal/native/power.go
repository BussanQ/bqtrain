package native

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

const powerSetting = "bq_keep_awake"

type powerLease struct {
	release func()
	done    <-chan struct{}
}
type powerControl struct {
	// Serialised by settingsMu along with the persistent setting.
	acquire func(context.Context) (powerLease, error)
	lease   powerLease
	problem string
}

func (p *powerControl) stop() {
	if p.lease.release != nil {
		p.lease.release()
	}
	p.lease = powerLease{}
}
func (p *powerControl) active() bool {
	if p.lease.release == nil {
		return false
	}
	select {
	case <-p.lease.done:
		p.stop()
		p.problem = "系统已结束防休眠，请重新开启"
		return false
	default:
		return true
	}
}
func (p *powerControl) start(ctx context.Context) error {
	if p.active() {
		return nil
	}
	acquire := p.acquire
	if acquire == nil {
		acquire = preventSleep
	}
	lease, err := acquire(ctx)
	if err != nil {
		p.problem = fmt.Sprintf("无法阻止系统自动休眠：%v", err)
		return errors.New(p.problem)
	}
	p.lease = lease
	p.problem = ""
	return nil
}
func (s *Service) restorePower() {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	if s.ctx.Err() == nil && s.member == nil && s.get(powerSetting, false) == true {
		if e := s.power.start(s.ctx); e != nil {
			s.log(e.Error())
		}
	}
}
func (s *Service) powerSettings(r *http.Request, m M) (M, error) {
	if s.member != nil || !s.owner() || location(r.Context()).Remote {
		return nil, noAccess
	}
	enabled := s.get(powerSetting, false) == true
	switch r.Method {
	case http.MethodGet:
	case http.MethodPut:
		next, ok := m["enabled"].(bool)
		if !ok {
			return nil, errors.New("请指定是否保持唤醒")
		}
		wasActive := s.power.active()
		if next {
			if err := s.power.start(s.ctx); err != nil {
				return nil, err
			}
		}
		if err := s.set(powerSetting, next); err != nil {
			if next && !wasActive {
				s.power.stop()
			}
			return nil, err
		}
		if !next {
			s.power.stop()
			s.power.problem = ""
		}
		enabled = next
	default:
		return nil, pass
	}
	return M{"enabled": enabled, "active": s.power.active(), "problem": s.power.problem}, nil
}
