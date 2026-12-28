package native

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	"time"

	"bqtrain/internal/hostenv"
)

type trainingState struct {
	python atomic.Pointer[string]
	sync.Mutex
	device        string
	cards         []M
	gpuSelectors  []string
	jobs          [2]*trainingJob
	pending       *startAttempt
	failedRequest string
	failedAt      time.Time
	export        *exportJob
	checkpoint    string
	loadID        string
	loadOptions   M
	preview       chan struct{}
	scoring       bool
	scorePID      int
}
type trainingJob struct {
	trainingStart                             time.Time
	lossSum                                   float64
	lossCount                                 int
	id, request, phase, message, problem, dir string
	media, active, stopping, save             bool
	pid                                       int
	pids                                      []int
	started                                   int64
	details, run, plan                        M
	offload                                   map[int]M
	changed                                   chan struct{}
	cancel                                    context.CancelFunc
}

func (j *trainingJob) signal() { close(j.changed); j.changed = make(chan struct{}) }
func (t *trainingState) busy() bool {
	if t.pending != nil {
		return true
	}
	for _, j := range t.jobs {
		if j != nil && j.active {
			return true
		}
	}
	return t.scoring || t.export != nil && t.export.active
}
func (s *Service) trainingBusy() bool {
	t := &s.training
	t.Lock()
	defer t.Unlock()
	return t.busy()
}
func (s *Service) TrainingPID() int {
	t := &s.training
	t.Lock()
	defer t.Unlock()
	for _, j := range t.jobs {
		if j != nil && j.active {
			return j.pid
		}
	}
	if t.scoring {
		return t.scorePID
	}
	if t.export != nil && t.export.active {
		return t.export.pid
	}
	return 0
}
func (s *Service) additionalTrainingPIDs() []int {
	t := &s.training
	t.Lock()
	defer t.Unlock()
	var pids []int
	for _, j := range t.jobs {
		if j == nil || !j.active {
			continue
		}
		for i, pid := range j.pids {
			if i > 0 && pid > 0 {
				pids = append(pids, pid)
			}
		}
	}
	return pids
}

func (s *Service) TrainingSummary() string {
	t := &s.training
	t.Lock()
	defer t.Unlock()
	for i, j := range t.jobs {
		if j == nil || !j.active {
			continue
		}
		if j.phase == "training_drafter" {
			return "正在训练草稿模型"
		}
		label := []string{"语言模型训练", "媒体训练"}[i]
		if n := num(j.details, "total_steps"); n > 0 {
			return fmt.Sprintf("%s · %d / %d 步", label, num(j.details, "step"), n)
		}
		return label + "准备中"
	}
	if t.scoring {
		return "正在试用决策模型"
	}
	if t.export != nil && t.export.active {
		return "正在导出模型"
	}
	return ""
}
func (s *Service) initTraining() error {
	t := &s.training
	t.preview = make(chan struct{}, 1)
	s.sharing.slots = make(chan struct{}, 2)
	if s.member != nil {
		host := &s.member.host.training
		t.device, t.cards, t.gpuSelectors = host.device, host.cards, host.gpuSelectors
	} else {
		t.device, t.cards, t.gpuSelectors = trainingDevice(s.ctx)
		installed := hostenv.InstalledTrainingFlavor(s.TrainingPython())
		if installed == "rocm" || installed == "xpu" || installed == "cpu" {
			t.device, t.cards, t.gpuSelectors = "cpu", []M{}, nil
		}
		if installed != "cpu" {
			s.torchAccelerators()
		}
	}
	_, e := s.db.Exec(`
 CREATE TABLE IF NOT EXISTS bq_train_runs(
 id TEXT PRIMARY KEY, request TEXT UNIQUE, media INTEGER NOT NULL, started INTEGER NOT NULL,
 record TEXT NOT NULL, config TEXT NOT NULL, acknowledged INTEGER NOT NULL DEFAULT 0);
 CREATE INDEX IF NOT EXISTS bq_train_time ON bq_train_runs(media,started DESC);
 CREATE TABLE IF NOT EXISTS bq_train_metrics(
 id TEXT REFERENCES bq_train_runs(id) ON DELETE CASCADE, step INTEGER, point TEXT NOT NULL, PRIMARY KEY(id,step));
 `+trainingActivitySQL+`
 UPDATE bq_train_runs SET record=json_set(record,'$.status','failed','$.error_message','上次训练意外中断，可从已保存的检查点恢复','$.ended_at',?)
 WHERE json_extract(record,'$.status')='running';`, time.Now().Unix())
	if e == nil {
		_, e = s.db.Exec(sharingSchema)
	}
	return e
}
func trainingPath(p string) bool {
	return strings.HasPrefix(p, "train/") || strings.HasPrefix(p, "export/") || strings.HasPrefix(p, "models/config/") ||
		p == "models/checkpoints" ||
		p == "models/export-size" ||
		p == "models/remote-code-approval" || p == "models/remote-code-scan" ||
		strings.HasPrefix(p, "settings/generation-presets/training") ||
		p == "datasets/upload"
}

var jobKey = regexp.MustCompile("^[a-zA-Z0-9_-]{1,128}$")

func (s *Service) trainingHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if strings.HasPrefix(p, "export/") || p == "models/checkpoints" || p == "models/export-size" {
		return s.exportHTTP(r, p, m)
	}
	if p == "train/catalog" {
		return s.trainingCatalog(r, m)
	}
	if p == "train/verify-sources" && r.Method == http.MethodPost {
		report, _, err := s.verifyTrainingAccess(r, str(m, "model"), str(m, "dataset"))
		return report, err
	}
	if p == "train/local-models" {
		return s.trainingLocalModels(r)
	}
	if p == "train/source-status" {
		return s.trainingSources(r, m)
	}
	if p == "train/cache-status" && r.Method == "POST" {
		return s.trainingCacheStatus(r, m)
	}
	if p == "datasets/upload" && r.Method == "POST" {
		return s.datasetUpload(w, r)
	}
	if p == "models/remote-code-approval" {
		return s.authorizeCode(r, m)
	}
	if strings.HasPrefix(p, "models/config/") || p == "models/remote-code-scan" {
		return s.trainingModel(r, p, m)
	}
	if strings.HasPrefix(p, "settings/generation-presets/training") {
		return s.mediaPresets(r, m)
	}
	if strings.HasPrefix(p, "train/start-requests/") {
		return s.startRequest(r, strings.TrimPrefix(p, "train/start-requests/"))
	}
	kind := 0
	route := strings.TrimPrefix(p, "train/")
	if strings.HasPrefix(route, "diffusion/") {
		kind = 1
		route = strings.TrimPrefix(route, "diffusion/")
	}
	if kind == 1 && strings.HasPrefix(route, "runs/") && strings.HasSuffix(route, "/sample") {
		return s.trainingSample(w, r, strings.TrimSuffix(strings.TrimPrefix(route, "runs/"), "/sample"))
	}
	if route == "runs" || strings.HasPrefix(route, "runs/") {
		return s.trainingHistory(r, kind, strings.TrimPrefix(strings.TrimPrefix(route, "runs"), "/"), m)
	}
	t := &s.training
	switch r.Method + " " + route {
	case "POST step-guidance":
		if kind != 0 {
			return nil, pass
		}
		return trainStepGuidance(m)
	case "GET status":
		return s.trainingStatus(kind, r.URL.Query().Get("brief") == "true")
	case "POST start":
		return s.startTraining(r.Context(), kind, m)
	case "POST stop", "POST reset":
		t.Lock()
		defer t.Unlock()
		j := t.jobs[kind]
		if j == nil || j.id != str(m, "expected_job_id") {
			return nil, errors.New("训练任务已变化，请刷新后重试")
		}
		if route == "reset" {
			if j.active {
				return nil, errors.New("训练中不能清空监控")
			}
			t.jobs[kind] = nil
		} else if e := j.stop(m["save"] == true); e != nil {
			return nil, e
		}
		return M{"status": "ok", "job_id": j.id}, nil
	case "POST progress":
		return s.trainingStream(w, r, kind)
	}
	if kind == 1 {
		return s.diffusionHTTP(w, r, route, m)
	}
	return s.trainingSetup(r, route, m)
}
func (j *trainingJob) stop(save bool) error {
	if j.pid == 0 {
		save = false
	}
	if !j.active {
		return errors.New("训练已结束")
	}
	// A stalled save can always be escalated to immediate cancellation.
	if j.stopping && (save || !j.save) {
		return nil
	}
	if save {
		f, e := os.OpenFile(join(j.dir, ".stop"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		f.Close()
		j.message = "已请求在安全步骤保存并停止"
	} else {
		j.message = "正在停止"
		j.cancel()
	}
	j.stopping = true
	j.save = save
	j.signal()
	return nil
}
func (s *Service) startRequest(r *http.Request, path string) (any, error) {
	key, action, _ := strings.Cut(path, "/")
	if !jobKey.MatchString(key) {
		return nil, errors.New("启动请求标识无效")
	}
	t := &s.training
	t.Lock()
	defer t.Unlock()
	if pending := t.pending; pending != nil && pending.key == key {
		switch r.Method + " " + action {
		case "GET ":
			return pending.status(), nil
		case "POST cancel":
			pending.cancelled = true
			pending.cancel()
			return pending.status(), nil
		default:
			return nil, pass
		}
	}
	var id string
	if e := s.db.QueryRow("SELECT id FROM bq_train_runs WHERE request=?", key).Scan(&id); e != nil {
		if e == sql.ErrNoRows && key == t.failedRequest && time.Since(t.failedAt) < 5*time.Minute &&
			(r.Method == "GET" && action == "" || r.Method == "POST" && action == "cancel") {
			return M{"state": "rejected", "start_request_id": key, "message": "训练准备未完成"}, nil
		}
		return nil, errors.New("未找到启动请求")
	}
	v := M{"job_id": id, "state": "accepted", "message": "已受理"}
	switch r.Method + " " + action {
	case "GET ":
		return v, nil
	case "POST acknowledge":
		_, e := s.db.Exec("UPDATE bq_train_runs SET acknowledged=1 WHERE id=?", id)
		return v, e
	case "POST cancel":
		for _, j := range t.jobs {
			if j != nil && j.id == id && j.active && j.pid == 0 {
				if e := j.stop(false); e != nil {
					return nil, e
				}
				return M{"job_id": id, "state": "rejected", "message": "已取消"}, nil
			}
		}
		return v, nil
	}
	return nil, pass
}

// Keep numeric token budgets and tokenization options while removing
// credentials in both camelCase and snake_case, including nested presets.
func safeTrainingConfig(m M) M {
	clean := M{}
	for k, v := range m {
		key := strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(k))
		if strings.HasPrefix(k, "_") || strings.HasSuffix(key, "token") || strings.Contains(key, "password") ||
			strings.Contains(key, "secret") ||
			strings.Contains(key, "accesskey") ||
			strings.Contains(key, "apikey") ||
			strings.Contains(key, "credential") ||
			key == "authorization" ||
			key == "releasemodels" || key == "trustremotecode" ||
			key == "approvedremotecodefingerprint" ||
			key == "startrequestid" {
			continue
		}
		clean[k] = safeTrainingValue(v)
	}
	return clean
}
func safeTrainingValue(v any) any {
	switch x := v.(type) {
	case M:
		return safeTrainingConfig(x)
	case []any:
		dst := make([]any, len(x))
		for i, val := range x {
			dst[i] = safeTrainingValue(val)
		}
		return dst
	}
	return v
}

func (s *Service) startTraining(ctx context.Context, kind int, m M) (any, error) {
	return s.admitTraining(ctx, kind, m, s.validateTraining)
}

func (s *Service) admitTraining(
	ctx context.Context,
	kind int,
	m M,
	validate func(context.Context, int, M) error,
) (response any, startErr error) {
	t := &s.training
	key := str(m, "start_request_id")
	if key == "" {
		key = randomID()
	}
	if !jobKey.MatchString(key) {
		return nil, errors.New("启动请求标识无效")
	}
	result := func(id string) M { return M{"status": "accepted", "job_id": id, "start_request_id": key} }
	lookup := func() (string, error) {
		var id string
		e := s.db.QueryRow("SELECT id FROM bq_train_runs WHERE request=?", key).Scan(&id)
		if e == sql.ErrNoRows {
			return "", nil
		}
		return id, e
	}
	if id, e := lookup(); e != nil || id != "" {
		return result(id), e
	}
	t.Lock()
	if existing := t.pending; existing != nil && existing.key == key {
		t.Unlock()
		return existing.wait(ctx, kind)
	}
	if id, e := lookup(); e != nil || id != "" {
		t.Unlock()
		return result(id), e
	}
	if t.busy() {
		t.Unlock()
		return nil, errors.New("已有训练或导出任务正在执行")
	}
	checking, cancel := context.WithCancel(ctx)
	unbind := context.AfterFunc(s.ctx, cancel)
	defer unbind()
	attempt := &startAttempt{key: key, kind: kind, done: make(chan struct{}), cancel: cancel}
	t.pending = attempt
	if t.failedRequest == key {
		t.failedRequest = ""
	}
	t.Unlock()
	validation := validate(checking, kind, m)
	t.Lock()
	defer t.Unlock()
	defer func() { t.finishAttempt(attempt, response, startErr) }()
	if attempt.cancelled {
		return nil, errors.New("已取消训练准备")
	}
	if err := checking.Err(); err != nil {
		return nil, err
	}
	if validation != nil {
		return nil, validation
	}
	// Recheck after acquiring the same lock as artifact deletion.
	initialStep := 0
	if path := str(m, "resume_from_checkpoint"); path != "" {
		if e := s.validateCheckpoint(path, kind, m); e != nil {
			return nil, e
		}
		initialStep = num(configAt(join(path, "bq_state.json")), "step")
	}
	if e := s.ctx.Err(); e != nil {
		return nil, e
	}
	id := randomID()
	dir, e := s.libraryDefaultDir("fineTunes", true)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	name := "run-" + id
	if kind == 1 && str(m, "output_dir") != "" {
		name = str(m, "output_dir")
	}
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return nil, errors.New("请使用单个新目录名保存训练产物")
	}
	if e = dir.Mkdir(name, 0700); e != nil {
		return nil, e
	}
	if e = dir.WriteFile(join(name, trainingMarker), []byte(id), 0600); e != nil {
		dir.Remove(name)
		return nil, e
	}
	out := join(dir.Name(), name)
	model, dataset, steps := str(m, "model_name"), str(m, "hf_dataset"), num(m, "max_steps")
	if local := list(m["local_datasets"]); len(local) > 0 {
		dataset = fmt.Sprint(local[0])
	}
	if dataset == "" {
		dataset = str(obj(m["s3_config"]), "bucket")
	}
	if kind == 1 {
		model, dataset, steps = str(m, "base_model"), str(m, "data_dir"), num(m, "train_steps")
	}
	backend := s.training.backend(m)
	started := time.Now().Unix()
	run := M{
		"parallel_mode":       m["parallel_mode"],
		"world_size":          m["world_size"],
		"backend":             backend,
		"id":                  id,
		"job_id":              id,
		"status":              "running",
		"model_name":          model,
		"project_name":        m["project_name"],
		"dataset_name":        dataset,
		"started_at":          started,
		"total_steps":         steps,
		"final_step":          0,
		"output_dir":          out,
		"artifacts_available": false,
		"can_resume":          false,
		"diffusion":           kind == 1,
	}
	if kind == 1 {
		run["family"] = m["model_family"]
		run["base_model"] = model
		run["samples"] = []M{}
	}
	_, e = s.db.Exec(
		"INSERT INTO bq_train_runs(id,request,media,started,record,config) VALUES (?,?,?,?,?,?)",
		id,
		key,
		kind,
		started,
		encode(run),
		encode(safeTrainingConfig(m)),
	)
	if e != nil {
		dir.Remove(join(name, trainingMarker))
		dir.Remove(name)
		return nil, e
	}
	lifetime, cancel := context.WithCancel(s.ctx)
	plan := obj(m["_plan"])
	delete(m, "_plan")
	j := &trainingJob{
		plan:    plan,
		pids:    make([]int, num(m, "world_size")),
		id:      id,
		request: key,
		phase:   "preparing",
		message: "正在准备训练环境",
		started: started,
		dir:     out,
		media:   kind == 1,
		active:  true,
		cancel:  cancel,
		changed: make(chan struct{}),
		run:     run,
		details: M{
			"eval_steps":    m["eval_steps"],
			"parallel_mode": m["parallel_mode"],
			"world_size":    m["world_size"],
			"backend":       backend,
			"job_id":        id,
			"initial_step":  initialStep, "streaming": m["dataset_streaming"] == true,
			"step":        0,
			"total_steps": steps,
			"output_dir":  out,
		},
	}
	t.jobs[kind] = j
	s.log("已调度训练 " + id + " · " + backend)
	m["output_dir"] = out
	if logs := str(m, "tensorboard_dir"); m["enable_tensorboard"] == true && filepath.IsLocal(logs) {
		m["tensorboard_dir"] = join(out, logs)
	}
	s.wg.Go(func() { s.train(lifetime, j, m) })
	return result(id), nil
}

func (s *Service) train(ctx context.Context, j *trainingJob, m M) {
	defer j.cancel()
	t := &s.training
	op := "train"
	if j.media {
		op = "diffusion"
	}
	var result M
	release, e := s.trainingLease(ctx, j, m)
	if e == nil {
		defer release()
		result, e = s.runTrainingGroup(ctx, op, m, func(rank, pid int) {
			t.Lock()
			j.pids[rank] = pid
			if rank == 0 {
				j.pid = pid
			}
			t.Unlock()
		}, func(event M) error {
			t.Lock()
			defer t.Unlock()
			if event["event"] == "offload" {
				if !j.media {
					j.recordOffload(event)
				}
				return nil
			}
			if event["event"] == "byte_meter" {
				if j.phase == "loading_model" || j.phase == "loading_dataset" {
					j.details["transfer"] = M{
						"bytes_done":       event["bytes_done"],
						"bytes_total":      event["bytes_total"],
						"bytes_per_second": event["bytes_per_second"],
						"eta_seconds":      event["eta_seconds"],
					}
					j.signal()
				}
				return nil
			}
			if msg := str(event, "message"); msg != "" && !j.stopping {
				j.message = msg
			}
			if p := str(event, "phase"); p != "" {
				if p != j.phase {
					delete(j.details, "transfer")
				}
				if p == "training" && j.trainingStart.IsZero() {
					j.trainingStart = time.Now()
				}
				j.phase = p
			}
			switch event["event"] {
			case "progress":
				step := num(event, "step")
				if step < num(j.details, "step") {
					return errors.New("训练步数异常")
				}
				metricSteps := maps.Clone(obj(j.details["metric_steps"]))
				for _, k := range []string{"step", "total_steps", "loss", "epoch", "learning_rate", "grad_norm", "eval_loss", "video_loss", "audio_loss", "num_tokens", "rl_metrics", "memory_peaks"} {
					if event[k] != nil {
						j.details[k] = event[k]
						metricSteps[k] = step
					}
				}
				j.details["metric_steps"] = metricSteps
				j.measureRate(time.Now(), step)
				for _, k := range []string{"gpu_peak_allocated_bytes", "gpu_peak_reserved_bytes", "host_peak_rss_bytes", "host_peak_commit_bytes"} {
					if n := num(obj(event["memory_peaks"]), k); n > num(j.run, k) {
						j.run[k] = n
					}
				}
				j.run["final_step"], j.run["final_loss"], j.run["total_steps"] = step, j.details["loss"], j.details["total_steps"]
				j.run["step"], j.run["loss"] = step, j.details["loss"]
				if j.media {
					if loss, ok := event["loss"].(float64); ok {
						j.lossSum += loss
						j.lossCount++
						j.run["avg_loss"] = j.lossSum / float64(j.lossCount)
					}
					j.run["updated_at"] = time.Now().Unix()
				}
				if _, err := s.db.Exec(`INSERT INTO bq_train_metrics(id,step,point) VALUES (?,?,?) ON CONFLICT(id,step) DO UPDATE SET point=json_patch(point,excluded.point)`, j.id, step, encode(event)); err != nil {
					return err
				}
			case "checkpoint":
				step := num(event, "step")
				path := join(j.dir, fmt.Sprintf("checkpoint-%d", step))
				if step > 0 && checkpointReady(path) {
					j.run["checkpoint_step"], j.run["checkpoint_path"], j.run["can_resume"] = step, path, true
					j.run["artifacts_available"] = true
				}
			case "sample":
				j.run["samples"] = append(j.run["samples"].([]M), event)
			}
			j.signal()
			return s.persistTraining(j)
		})
	}
	if e == nil && result["stopped"] != true && !j.media && obj(m["drafter"])["enabled"] == true {
		var stopped bool
		stopped, e = s.trainDrafter(ctx, j, m)
		if e != nil {
			e = fmt.Errorf("主模型已保存，草稿阶段未完成：%w", e)
		}
		if stopped {
			result["stopped"] = true
		}
	}
	t.Lock()
	defer t.Unlock()
	j.active = false
	j.pid = 0
	switch {
	case j.stopping && !j.save:
		j.phase, j.message = "stopped", "训练已停止"
	case e != nil:
		j.phase, j.problem = "failed", e.Error()
		if ctx.Err() != nil {
			j.problem = "运行环境关闭，训练已中断"
		}
		j.message = j.problem
	case result["stopped"] == true:
		j.phase, j.message = "stopped", "训练已停止并保存"
	default:
		j.phase, j.message = "completed", "训练已完成"
	}
	if result != nil {
		j.run["artifacts_available"] = true
		if j.media {
			j.run["lora_path"] = result["lora_path"]
			j.run["catalog_path"] = result["lora_path"]
			j.run["saved"] = true
		}
	}
	j.run["status"], j.run["message"], j.run["error_message"] = j.phase, j.message, j.problem
	j.run["ended_at"], j.run["duration_seconds"] = time.Now().Unix(), time.Now().Unix()-j.started
	if j.media {
		j.run["updated_at"] = j.run["ended_at"]
	}
	if err := s.persistTraining(j); err != nil {
		s.log("写入训练记录失败：" + err.Error())
	}
	s.log("训练 " + j.id + " · " + j.message)
	s.invalidate()
	j.signal()
}
func (s *Service) persistTraining(j *trainingJob) error {
	_, e := s.db.Exec("UPDATE bq_train_runs SET record=? WHERE id=?", encode(j.run), j.id)
	return e
}

func (s *Service) trainingStatus(kind int, brief bool) (M, error) {
	t := &s.training
	t.Lock()
	if state := t.validating(kind); state != nil {
		t.Unlock()
		return state, nil
	}
	j := t.jobs[kind]
	if j == nil {
		t.Unlock()
		return M{
			"phase":               "idle",
			"status":              "idle",
			"active":              false,
			"is_training_running": false,
			"warnings":            []string{},
			"samples":             []M{},
			"job_id":              "",
		}, nil
	}
	v := M{
		"phase":               j.phase,
		"status":              j.phase,
		"message":             j.message,
		"error":               j.problem,
		"active":              j.active,
		"job_id":              j.id,
		"is_training_running": j.active,
		"start_request_id":    j.request,
		"start_request_state": "accepted",
		"warnings":            j.plan["warnings"],
		"parallel":            j.plan,
		"details":             maps.Clone(j.details),
	}
	if j.media {
		maps.Copy(v, j.run)
		maps.Copy(v, j.details)
		v["status"] = j.phase
	}
	v["stopping"], v["save_requested"] = j.stopping, j.save
	t.Unlock()
	if brief {
		delete(v, "samples")
		return v, nil
	}
	series, e := s.trainingMetrics(j.id, 3000)
	v["metric_history"] = series
	return v, e
}
func (s *Service) trainingStream(w http.ResponseWriter, r *http.Request, kind int) (any, error) {
	id := r.URL.Query().Get("expected_job_id")
	t := &s.training
	t.Lock()
	j := t.jobs[kind]
	t.Unlock()
	if j == nil || j.id != id {
		return nil, errors.New("训练任务已变化")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	ctl := http.NewResponseController(w)
	heartbeat := time.NewTicker(12 * time.Second)
	defer heartbeat.Stop()
	event := "progress"
	for {
		t.Lock()
		data := encode(j.details)
		done := !j.active
		changed := j.changed
		t.Unlock()
		if done {
			event = "complete"
		}
		if _, e := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, data); e != nil || ctl.Flush() != nil || done {
			return nil, sent
		}
		select {
		case <-r.Context().Done():
			return nil, sent
		case <-s.ctx.Done():
			return nil, sent
		case <-changed:
			event = "progress"
		case <-heartbeat.C:
			event = "heartbeat"
		}
	}
}
