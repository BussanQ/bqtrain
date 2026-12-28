package native

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Each event stream owns one subscription. The grace period lets a browser
// reload or another signed-in tab take over without cancelling a local run.
type runViewers struct {
	sync.Mutex
	listeners int
	timer     *time.Timer
	epoch     uint64
	done      bool
	cancel    context.CancelFunc
	grace     time.Duration
}

func (v *runViewers) start(cancel context.CancelFunc, grace time.Duration) {
	v.Lock()
	defer v.Unlock()
	v.cancel = cancel
	v.grace = grace
	if grace >= 0 {
		v.arm(max(grace, time.Minute))
	}
}
func (v *runViewers) arm(d time.Duration) {
	v.epoch++
	id := v.epoch
	if v.timer != nil {
		v.timer.Stop()
	}
	v.timer = time.AfterFunc(d, func() {
		v.Lock()
		defer v.Unlock()
		if !v.done && v.epoch == id && v.listeners == 0 && v.cancel != nil {
			v.cancel()
		}
	})
}
func (v *runViewers) subscribe() func() {
	v.Lock()
	if v.done || v.cancel == nil {
		v.Unlock()
		return func() {}
	}
	v.epoch++
	v.listeners++
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	v.Unlock()
	return sync.OnceFunc(func() {
		v.Lock()
		defer v.Unlock()
		v.listeners--
		if !v.done && v.listeners == 0 && v.grace >= 0 {
			v.arm(v.grace)
		}
	})
}
func (v *runViewers) finish() {
	v.Lock()
	defer v.Unlock()
	v.done = true
	v.cancel = nil
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
}
func (s *Service) chatGrace(srv *server, req M, thread, user string) time.Duration {
	if srv.external != nil || hasImageParts(req) || slices.Contains(list(req["enabled_tools"]), any("browser")) ||
		req["computer_session"] != nil {
		return 0
	}
	var attached int
	if e := s.db.QueryRow("SELECT coalesce(json_array_length(attachments_json),0) FROM chat_messages WHERE thread_id=? AND id=?", thread, user).Scan(&attached); e != nil ||
		attached > 0 {
		return 0
	}
	var raw string
	if s.db.QueryRow("SELECT value_json FROM chat_settings WHERE key='continueOnClose'").Scan(&raw) == nil &&
		raw == "false" {
		return time.Minute
	}
	return -1
}
