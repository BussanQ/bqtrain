package native

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type taskScheduler struct {
	service     *Service
	access      func() (bool, string)
	wake        chan struct{}
	busy        atomic.Bool
	init        sync.Mutex
	initialized bool
	worker      string
}

func (s *Service) StartScheduler(access func() (bool, string)) {
	q := &taskScheduler{service: s, access: access, wake: make(chan struct{}, 1), worker: "bq-go-" + randomID()}
	s.scheduler = q
	s.wg.Go(q.loop)
}
func (q *taskScheduler) ready() error {
	q.init.Lock()
	defer q.init.Unlock()
	if !q.initialized {
		if e := taskSchema(q.service.db); e != nil {
			return e
		}
		q.initialized = true
	}
	return nil
}
func (q *taskScheduler) signal() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// StudioExited runs after the managed process has exited and its reservation
// has been withdrawn from access(). A reassigned or settled run is left alone.
func (s *Service) StudioExited(reservation string) error {
	q := s.scheduler
	if q == nil || reservation == "" {
		return nil
	}
	defer q.signal()
	q.init.Lock()
	initialized := q.initialized
	q.init.Unlock()
	if !initialized {
		// No claims yet. In particular, don't open a locked owner's tables.
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE scheduled_task_runs
 SET status='failed',finished_at=?,error_code='interrupted',error='Studio 已退出，请检查结果后手动重试'
 WHERE status='running' AND (worker_id=? OR (id,worker_id) IN
 (SELECT run_id,worker_id FROM bq_studio_handoffs WHERE reservation=?))`, now(), reservation, reservation)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM bq_studio_handoffs WHERE reservation=?", reservation); err != nil {
		return err
	}
	return tx.Commit()
}

func (q *taskScheduler) loop() {
	s := q.service
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		case <-q.wake:
		}
		owner, studio := q.access()
		if !owner || s.ctx.Err() != nil {
			continue
		}
		if e := q.ready(); e != nil {
			s.log("无法初始化任务表：" + e.Error())
			continue
		}
		task, run, e := q.claim(now(), studio)
		if e != nil {
			s.log("任务调度失败：" + e.Error())
			continue
		}
		if run == nil {
			continue
		}
		q.busy.Store(true)
		q.execute(task, run)
		q.busy.Store(false)
		q.signal()
	}
}

func taskModel(t M) (string, string) {
	model := str(t, "model")
	if i := strings.LastIndex(model, ":"); i > 1 && !strings.ContainsAny(model[i+1:], "/\\") {
		return model[:i], model[i+1:]
	}
	return model, ""
}
func taskUsesTools(t M) bool {
	return len(list(t["tools"])) > 0 || len(list(t["mcpServerIds"])) > 0 || t["skills"] != nil
}

func (s *Service) taskBlocked(t M) bool {
	return !s.cfg.Tools && taskUsesTools(t)
}

// Use the same decision for dispatch, saved tasks and unsaved drafts.
func (s *Service) taskStudioReason(db reader, t M) string {
	if usesAgent(t) {
		return ""
	}
	switch {
	case t["access"] == "full":
		return "完全访问需由 Studio 验证权限。"
	case taskUsesTools(t):
		return "所选工具、技能或连接器需要 Studio 执行。"
	case t["studioContext"] == true:
		return "学习记忆或项目目录上下文需要 Studio 处理。"
	case strings.HasPrefix(str(t, "model"), "external::"):
		id, _ := externalTarget(str(t, "model"))
		if p, e := providerByID(db, id); e == nil && p["native"] == true {
			return ""
		}
		return "此提供商需要 Studio，或连接已移除。"
	}
	id, q := taskModel(t)
	s.mu.Lock()
	loaded := s.resident(str(t, "model")) != nil
	s.mu.Unlock()
	if loaded {
		return ""
	}
	// Explicit GGUF targets always work with the native backend, even if
	// compatibility mode was previously selected for a different model.
	if id == "" {
		if s.cfg.StudioInference {
			return "当前推理配置需要 Studio 提供模型。"
		}
		return ""
	}
	// The scheduler can hold a DB transaction here. Resolve local paths
	// without inventory or settings queries on the same connection.
	if filepath.IsAbs(id) && !gguf(id) {
		row, _ := one(db, "SELECT value_json FROM app_settings WHERE key=?", overrides)
		repo := ""
		if snap := snapshotRoot(join(id, "config.json")); snap != "" {
			repo = strings.ReplaceAll(strings.TrimPrefix(filepath.Base(filepath.Dir(filepath.Dir(snap))), "models--"), "--", "/")
		}
		prefs, _ := resolveOverride(obj(row["value"]), id, q, repo)
		setting, _ := one(db, "SELECT value_json FROM app_settings WHERE key=?", defaultEngineKey)
		path := id
		if strings.HasSuffix(path, ".safetensors") {
			path = filepath.Dir(path)
		}
		if q != "" && msPrecision.MatchString(q) && filepath.Base(path) != q {
			path = join(path, q)
		}
		v, ok := checkpointWeight(path, "custom", repo, "")
		var info M
		if ok {
			info, _ = v.metadata()
		}
		switch chooseEngine(v, info, prefs, str(setting, "value")).Engine {
		case "mlx-lm", "splash", "llama.cpp":
			return ""
		}
	}
	if !gguf(id) && q == "" && !strings.Contains(strings.ToLower(id), "gguf") {
		return "所选模型需要 Studio 推理。"
	}
	return ""
}

// BEGIN IMMEDIATE serializes manual and timed claims across all desktop
// processes. Advancing next_run_at and claiming the occurrence are atomic.
// Stale work is reported as interrupted, never replayed as a second side effect.
func (q *taskScheduler) claim(ts int64, studioWorker string) (M, M, error) {
	// Do not acquire the SQLite writer lock for an idle poll.
	var pending bool
	if e := q.service.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM scheduled_tasks WHERE enabled=1 AND next_run_at<=?)
 OR EXISTS(SELECT 1 FROM scheduled_task_runs WHERE status='queued' OR (status='running' AND coalesce(heartbeat_at,started_at,created_at)<?))`, ts, ts-120000).Scan(&pending); e != nil || !pending {
		return nil, nil, e
	}
	tx, e := q.service.db.Begin()
	if e != nil {
		return nil, nil, e
	}
	defer tx.Rollback()
	_, e = tx.Exec(`UPDATE scheduled_task_runs SET status='failed',finished_at=?,error_code='interrupted',error='执行中断，请检查结果后手动重试' WHERE status='running' AND coalesce(heartbeat_at,started_at,created_at)<?`, ts, ts-120000)
	if e != nil {
		return nil, nil, e
	}
	var running bool
	if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE status='running')").Scan(&running); e != nil || running {
		return nil, nil, e
	}
	candidates, e := taskRows(tx, `WHERE owner_subject='unsloth' AND (id IN (SELECT task_id FROM scheduled_task_runs WHERE status='queued')
 OR (enabled=1 AND next_run_at<=?)) ORDER BY NOT EXISTS (SELECT 1 FROM scheduled_task_runs r WHERE r.task_id=scheduled_tasks.id AND r.status='queued'),
 (SELECT min(created_at) FROM scheduled_task_runs r WHERE r.task_id=scheduled_tasks.id AND r.status='queued'),next_run_at,created_at`, ts)
	if e != nil {
		return nil, nil, e
	}
	for _, t := range candidates {
		delegate := q.service.taskStudioReason(tx, t) != ""
		if !usesAgent(t) && studioWorker != "" && str(t, "model") == "" {
			count, _ := q.service.ModelState()
			delegate = delegate || count == 0
		}
		if q.service.taskBlocked(t) || delegate && studioWorker == "" {
			continue
		}
		id := str(t, "id")
		var rid string
		var load bool
		e = tx.QueryRow("SELECT id,allow_model_load FROM scheduled_task_runs WHERE task_id=? AND status='queued' ORDER BY created_at,rowid LIMIT 1", id).Scan(&rid, &load)
		worker := q.worker
		if delegate {
			// The loop's snapshot may predate shutdown. Recheck inside the
			// write transaction so an exit either sees this claim or fences it.
			if owner, current := q.access(); !owner || current != studioWorker {
				return nil, nil, nil
			}
			worker = studioWorker
		} else if q.access != nil {
			if owner, _ := q.access(); !owner {
				return nil, nil, nil
			}
		}
		switch e {
		case nil:
			_, e = tx.Exec("UPDATE scheduled_task_runs SET status='running',started_at=?,heartbeat_at=?,worker_id=? WHERE id=? AND status='queued'", ts, ts, worker, rid)
		case sql.ErrNoRows:
			next, err := nextTime(t, ts, int64(num(t, "nextRunAt")))
			if err != nil {
				// An obsolete timezone or unsupported legacy plan must not starve
				// unrelated jobs, nor silently execute under a different schedule.
				_, e = tx.Exec(`INSERT INTO scheduled_task_runs(id,task_id,source,status,scheduled_for,created_at,finished_at,error_code,error)
 VALUES(?,?,'schedule','failed',?,?,?,'invalid_schedule',?)`, randomID(), id, t["nextRunAt"], ts, ts, err.Error())
				if e != nil {
					return nil, nil, e
				}
				if _, e = tx.Exec("UPDATE scheduled_tasks SET enabled=0,next_run_at=NULL WHERE id=?", id); e != nil {
					return nil, nil, e
				}
				continue
			}
			rid = randomID()
			load = t["allowModelLoad"] == true
			_, e = tx.Exec(`INSERT INTO scheduled_task_runs(id,task_id,source,status,scheduled_for,created_at,started_at,heartbeat_at,worker_id,allow_model_load)
 VALUES(?,?,'schedule','running',?,?,?,?,?,?)`, rid, id, t["nextRunAt"], ts, ts, ts, worker, load)
			if e == nil {
				_, e = tx.Exec("UPDATE scheduled_tasks SET next_run_at=? WHERE id=?", next, id)
			}
		}
		if e != nil {
			return nil, nil, e
		}
		if delegate {
			// Publish only after advancing the schedule, under the same
			// writer lock. No subsequent save may reuse this reservation.
			if _, e = tx.Exec(`INSERT INTO bq_studio_pending
 (run_id,task_id,reservation,task_updated_at,allow_model_load) VALUES(?,?,?,?,?)`,
				rid, id, worker, t["updatedAt"], load); e != nil {
				return nil, nil, e
			}
		}
		if e = tx.Commit(); e != nil {
			return nil, nil, e
		}
		if delegate {
			return nil, nil, nil
		}
		return t, M{"id": rid, "load": load, "startedAt": ts}, nil
	}
	return nil, nil, tx.Commit()
}
func (q *taskScheduler) execute(task, run M) {
	s := q.service
	ctx, cancel := context.WithTimeout(s.ctx, time.Duration(num(task, "maxRunMinutes"))*time.Minute)
	defer cancel()
	id := str(run, "id")
	// A deleted task, lost ownership or shutdown cancels loading and inference.
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			owner, _ := q.access()
			res, e := s.db.Exec("UPDATE scheduled_task_runs SET heartbeat_at=? WHERE id=? AND worker_id=? AND status='running'", now(), id, q.worker)
			if !owner || e != nil {
				cancel()
				return
			}
			if n, _ := res.RowsAffected(); n != 1 {
				cancel()
				return
			}
		}
	}()
	answer, err := s.scheduledAnswer(ctx, task, run)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	cancel()
	<-finished
	if e := q.settle(task, run, answer, err); e != nil {
		if err == nil {
			e = q.settle(task, run, nil, e)
		}
		if e != nil {
			s.log("无法保存任务结果：" + e.Error())
		}
	}
}
func (q *taskScheduler) settle(t, r, a M, problem error) error {
	tx, e := q.service.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	var present bool
	e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE id=? AND worker_id=? AND status='running')", r["id"], q.worker).Scan(&present)
	if e != nil || !present {
		return e
	}
	status := "succeeded"
	var code, message, thread any
	if problem != nil {
		status, code, message = "failed", "generation_failed", problem.Error()
		if errors.Is(problem, context.Canceled) {
			code, message = "interrupted", "执行已中断"
		}
		if errors.Is(problem, context.DeadlineExceeded) {
			code, message = "timeout", "任务超时"
		}
	} else {
		thread, e = saveScheduledChat(tx, t, r, a)
		if e != nil {
			return e
		}
	}
	_, e = tx.Exec("UPDATE scheduled_task_runs SET status=?,thread_id=?,model=?,finished_at=?,error_code=?,error=? WHERE id=?", status, thread, a["model"], now(), code, message, r["id"])
	if e != nil {
		return e
	}
	_, e = tx.Exec(`DELETE FROM scheduled_task_runs WHERE rowid IN (SELECT rowid FROM scheduled_task_runs WHERE task_id=? AND finished_at IS NOT NULL ORDER BY created_at DESC,rowid DESC LIMIT -1 OFFSET 20)`, t["id"])
	if e != nil {
		return e
	}
	return tx.Commit()
}
