package native

import (
	"context"
	"errors"
	"time"
)

// The validation window precedes the database record. Keep exactly one
// reservation per service and let duplicate HTTP requests join its result.
// No prompt, source path or credential is kept in the reservation.
type startAttempt struct {
	key       string
	kind      int
	cancel    context.CancelFunc
	cancelled bool
	done      chan struct{}
	result    any
	err       error
}

func (a *startAttempt) status() M {
	if a.cancelled {
		return M{"state": "rejected", "start_request_id": a.key, "message": "已取消训练准备"}
	}
	return M{"state": "pending", "start_request_id": a.key, "message": "正在检查训练配置和数据"}
}

func (a *startAttempt) wait(ctx context.Context, kind int) (any, error) {
	if a.kind != kind {
		return nil, errors.New("启动请求类型不匹配")
	}
	select {
	case <-a.done:
		return a.result, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Called with the training lock held. Closing done publishes the immutable
// response to all waiters, including requesters which joined during validation.
func (t *trainingState) finishAttempt(a *startAttempt, result any, err error) {
	t.pending = nil
	if err != nil {
		t.failedRequest, t.failedAt = a.key, time.Now()
	}
	a.result, a.err = result, err
	close(a.done)
	a.cancel()
}

func (t *trainingState) validating(kind int) M {
	a := t.pending
	if a == nil || a.kind != kind {
		return nil
	}
	state := a.status()
	phase := "preparing"
	if a.cancelled {
		phase = "cancelled"
	}
	return M{"phase": phase, "status": phase, "is_training_running": false, "active": false,
		"start_request_id": a.key, "start_request_state": state["state"], "message": state["message"],
		"job_id": "", "warnings": []string{}, "samples": []M{}}
}
