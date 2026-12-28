package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/recipe"
)

// Running state belongs to the owner session, not to the HTTP request or
// the currently open view. Only immutable snapshots are released to callers.
type recipeJob struct {
	sourceProgress                                M
	id, recipeID, name, mode                      string
	started                                       int64
	cancel                                        context.CancelFunc
	settings                                      M
	plan                                          *recipe.Plan
	target, workers, batchSize                    int
	mu                                            sync.Mutex
	status, stage, column, problem, artifact      string
	ended                                         int64
	processed, failed, succeeded, batch, filtered int
	metrics                                       map[string]*recipeMeasure
	analysis                                      M
	events                                        []recipeEvent
	seq                                           int
	changed                                       chan struct{}
	samples                                       []json.RawMessage
	transformed                                   map[string][]json.RawMessage
	pending                                       map[string]M
	sampleBytes                                   int
	usage                                         map[string]*recipeUsage
}

type recipeEvent struct {
	Seq       int     `json:"seq"`
	Timestamp float64 `json:"ts"`
	Message   string  `json:"message"`
}
type recipeUsage struct {
	Model                          string
	Input, Output, Success, Failed int
}

func recipeInt(m M, key string, defaultValue int) int {
	if m[key] == nil {
		return defaultValue
	}
	return num(m, key)
}

func compileRecipe(m M) (*recipe.Plan, error) {
	cfg, run := obj(m["recipe"]), obj(m["run"])
	if recipeHasSecrets(cfg) || recipeHasSecrets(run) {
		return nil, errors.New("请删除配方中的明文密钥，使用 api_key_env")
	}
	if len(encode(cfg)) > 8<<20 {
		return nil, errors.New("配方超过 8 MiB")
	}
	if run["rows"] != nil && (!recipeTime(run, "rows") || num(run, "rows") < 1 || num(run, "rows") > 10000000) {
		return nil, errors.New("目标行数须是 1 至 10000000 的整数")
	}
	kind := str(run, "execution_type")
	if kind != "" && kind != "preview" && kind != "full" {
		return nil, errors.New("生成类型无效")
	}
	if recipeMode(run) == "preview" && num(run, "rows") > 10000 {
		return nil, errors.New("预览最多 10000 行，大批量请使用生成数据集")
	}
	settings := obj(run["run_config"])
	for key, bounds := range map[string][2]int{"buffer_size": {1, 1000000}, "non_inference_max_parallel_workers": {1, 128}, "shutdown_error_window": {1, 100000}, "max_conversation_restarts": {0, 100}, "max_conversation_correction_steps": {0, 100}} {
		if settings[key] != nil &&
			(!recipeTime(settings, key) || num(settings, key) < bounds[0] || num(settings, key) > bounds[1]) {
			return nil, fmt.Errorf("%s 应为 %d 至 %d 的整数", key, bounds[0], bounds[1])
		}
	}
	if v := settings["shutdown_error_rate"]; v != nil {
		if f, ok := v.(float64); !ok || f < 0 || f > 1 {
			return nil, errors.New("停止错误率应为 0 至 1 之间的数字")
		}
	}
	p, err := recipe.Compile(cfg)
	if err != nil {
		return nil, err
	}
	if err = validateRecipeProviders(p, cfg); err != nil {
		return nil, err
	}
	return p, nil
}

func recipeMode(run M) string {
	if run["execution_type"] == "full" || str(run, "execution_type") == "" && run["preview"] == false {
		return "full"
	}
	return "preview"
}

func (s *Service) startRecipe(w http.ResponseWriter, m M) (any, error) {
	p, err := compileRecipe(m)
	if err != nil {
		return nil, err
	}
	run := obj(m["run"])
	settings := obj(run["run_config"])
	job := &recipeJob{
		id:       randomID()[:32],
		recipeID: str(m, "recipe_id"),
		name:     strings.TrimSpace(str(run, "run_name")),
		mode:     recipeMode(run),
		started:  now(),
		plan:     p,
		settings: settings,
		target:   recipeInt(run, "rows", 5),
		workers:  min(16, recipeInt(settings, "non_inference_max_parallel_workers", 4)),
		batchSize: recipeInt(
			settings,
			"buffer_size",
			1000,
		),
		status:  "pending",
		stage:   "等待生成",
		changed: make(chan struct{}),
		usage:   map[string]*recipeUsage{},
	}
	if job.name == "" {
		job.name = "未命名数据集"
	}
	if len(job.name) > 1024 {
		return nil, errors.New("请缩短任务名称")
	}
	if job.recipeID != "" && !recipeID(job.recipeID) {
		return nil, errors.New("配方标识无效")
	}
	if (job.target+job.batchSize-1)/job.batchSize > 10000 && job.mode == "full" && run["merge_batches"] != true {
		return nil, errors.New("分片数量过多，请增加缓冲区行数或勾选合并批次")
	}
	if !s.recipes.busy.CompareAndSwap(false, true) {
		return recipeFailure(w, 409, "已有配方正在运行")
	}
	runtime, err := s.recipeRuntime(job, obj(m["recipe"]))
	if err != nil {
		s.recipes.busy.Store(false)
		return nil, err
	}
	job.event("已创建配方任务")
	if err = s.saveJob(job.snapshot()); err != nil {
		s.recipes.busy.Store(false)
		if err == errRecipeMissing {
			return recipeFailure(w, 404, err.Error())
		}
		return nil, err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	job.cancel = cancel
	s.recipes.mu.Lock()
	s.recipes.current = job
	s.recipes.mu.Unlock()
	// Handle owns a wait-group reference until this request returns.
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer func() {
			if recover() != nil {
				job.finish(s, errors.New("配方运行异常，请检查列参数和数据格式"))
			}
		}()
		job.finish(s, job.execute(ctx, s, runtime, run["merge_batches"] == true))
	}()
	return M{"job_id": job.id, "native": true}, nil
}

func (s *Service) saveJob(snapshot M) error {
	if str(snapshot, "recipeId") == "" {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = writeExecution(tx, snapshot, false); err != nil {
		return err
	}
	return tx.Commit()
}

// Caller holds j.mu (or the job is still private to the creator).
func (j *recipeJob) event(msg string) {
	j.seq++
	j.events = append(j.events, recipeEvent{j.seq, float64(now()) / 1000, msg})
	if len(j.events) > 500 {
		j.events = j.events[len(j.events)-500:]
	}
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *recipeJob) update(stage string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.stage = stage
	j.event(stage)
}

func (j *recipeJob) snapshot() M {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.snapshotLocked()
}

func (j *recipeJob) snapshotLocked() M {
	at := j.ended
	if at == 0 {
		at = now()
	}
	elapsed := max(.001, float64(at-j.started)/1000)
	rate := float64(j.processed) / elapsed
	progress := M{
		"done":     j.processed,
		"total":    j.target,
		"failed":   j.failed,
		"filtered": j.filtered,
		"percent":  100 * float64(j.processed) / float64(j.target),
		"rate":     rate,
	}
	if rate > 0 {
		progress["eta_sec"] = int(math.Ceil(float64(j.target-j.processed) / rate))
	}
	usage := M{}
	for alias, u := range j.usage {
		usage[alias] = M{
			"model":  u.Model,
			"tokens": M{"input": u.Input, "output": u.Output, "tps": int(float64(u.Output) / elapsed)},
			"requests": M{
				"success": u.Success,
				"failed":  u.Failed,
				"rpm":     int(60 * float64(u.Success+u.Failed) / elapsed),
			},
		}
	}
	state := M{
		"job_id":         j.id,
		"jobId":          j.id,
		"id":             j.id,
		"recipeId":       j.recipeID,
		"recipeName":     j.name,
		"createdAt":      j.started,
		"started_at":     float64(j.started) / 1000,
		"status":         j.status,
		"execution_type": j.mode,
		"executionType":  j.mode,
		"rows":           j.target,
		"dataset_rows":   j.succeeded,
		"current_column": j.column,
		"stage":          j.stage,
		"batch": M{
			"idx":   j.batch,
			"total": (j.target + j.batchSize - 1) / j.batchSize,
		},
		"progress":     progress,
		"model_usage":  usage,
		"lastEventId":  j.seq,
		"bqNative":     true,
		"has_analysis": j.analysis != nil,
	}
	if j.sourceProgress != nil {
		state["source_progress"] = maps.Clone(j.sourceProgress)
	}
	if met := j.metrics[j.column]; met != nil {
		state["column_progress"] = M{
			"done":    met.Rows,
			"total":   j.target,
			"percent": 100 * float64(met.Rows) / float64(j.target),
		}
	}
	if j.ended != 0 {
		state["finished_at"] = float64(j.ended) / 1000
	}
	if j.analysis != nil {
		state["analysis"] = j.analysis
		state["cols"] = len(j.analysis["columns"].([]string))
	}
	if j.ended == 0 {
		awaiting := []M{}
		for _, id := range slices.Sorted(maps.Keys(j.pending)) {
			awaiting = append(awaiting, j.pending[id])
		}
		state["approvals"] = awaiting
	}
	if j.problem != "" {
		state["error"] = j.problem
	}
	if j.artifact != "" {
		state["artifact_path"], state["artifactPath"] = j.artifact, j.artifact
	}
	return state
}

func (j *recipeJob) finish(s *Service, err error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	defer s.recipes.busy.Store(false)
	j.ended = now()
	j.plan = nil
	j.settings = nil
	j.column = ""
	switch {
	case j.artifact != "":
		j.status, j.stage = "completed", "数据集已生成"
	case j.status == "cancelling" || errors.Is(err, context.Canceled):
		j.status, j.stage = "cancelled", "已取消任务"
	case err != nil:
		j.status, j.stage, j.problem = "error", "生成失败", err.Error()
	default:
		j.status, j.stage = "completed", "预览已完成"
	}
	j.event(j.stage)
	if j.problem != "" {
		j.event(j.problem)
	}
	if e := s.saveJob(j.snapshotLocked()); e != nil && e != errRecipeMissing {
		j.event("保存运行摘要失败，请在退出前导出数据")
	} else if j.artifact != "" {
		s.forgetRecipeOutput(j.id)
	}
}

func (j *recipeJob) stream(ctx context.Context, w http.ResponseWriter, r *http.Request) (any, error) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	if after < 0 {
		return nil, errors.New("无效的事件位置")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ctl := http.NewResponseController(w)
	for {
		j.mu.Lock()
		start := max(0, after-(j.seq-len(j.events)))
		pending := slices.Clone(j.events[min(start, len(j.events)):])
		changed, done := j.changed, recipeTerminal(j.status)
		j.mu.Unlock()
		for _, event := range pending {
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", event.Seq, encode(event)); err != nil {
				return nil, sent
			}
			after = event.Seq
		}
		if ctl.Flush() != nil || done {
			return nil, sent
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return nil, sent
		case <-ctx.Done():
			return nil, sent
		case <-time.After(12 * time.Second):
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return nil, sent
			}
		}
	}
}

type rowResult struct {
	out recipe.Output
	err error
}

// Results are consumed in seed order even when requests finish out of order.
// Bound live responses by worker count, independently of Parquet shard size.
func (j *recipeJob) execute(ctx context.Context, s *Service, rt *recipeRuntime, merge bool) error {
	j.mu.Lock()
	if j.status == "cancelling" {
		j.mu.Unlock()
		return context.Canceled
	}
	j.status = "active"
	j.mu.Unlock()
	j.update("正在准备种子数据")
	seeds, e := s.recipeSeeds(ctx, j.plan, j.target, j.seedProgress)
	if e != nil {
		return e
	}
	if !s.owner() {
		return noAccess
	}
	output, e := s.createRecipeOutput(j)
	if e != nil {
		return e
	}
	defer output.close()
	if e = rt.prepare(ctx); e != nil {
		return e
	}
	j.update("正在生成数据")
	window := recipeInt(j.settings, "shutdown_error_window", 10)
	threshold, ok := j.settings["shutdown_error_rate"].(float64)
	if !ok {
		threshold = 0.5
	}
	recent := make([]bool, window)
	errorsInWindow := 0
	var lastError error
	tick := time.Now()
	for start := 0; start < j.target; {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !s.owner() {
			return noAccess
		}
		n := min(j.workers, j.target-start, j.batchSize-start%j.batchSize)
		results := make([]rowResult, n)
		var workers sync.WaitGroup
		for i := range n {
			workers.Go(func() {
				results[i].out, results[i].err = j.plan.Generate(ctx, seeds[(start+i)%len(seeds)], rt.invoke)
			})
		}
		workers.Wait()
		for i, result := range results {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			pos := start + i
			if recent[pos%window] {
				errorsInWindow--
			}
			recent[pos%window] = result.err != nil
			if result.err == nil && result.out.FilteredBy == "" {
				if e = output.add(result.out); e != nil {
					return e
				}
			} else if result.err != nil {
				lastError = result.err
				errorsInWindow++
			}
			j.mu.Lock()
			for column, valid := range result.out.Checks {
				met := j.measure(column)
				met.Rows++
				if !valid {
					met.Invalid++
				}
			}
			j.processed++
			j.batch = pos/j.batchSize + 1
			if result.err != nil {
				j.failed++
				if j.failed <= 3 || j.settings["async_trace"] == true {
					j.event(fmt.Sprintf("第 %d 行：%s", pos+1, result.err))
				}
			} else if result.out.FilteredBy != "" {
				j.filtered++
				j.measure(result.out.FilteredBy).Filtered++
			} else {
				j.succeeded++
			}
			if pos+1 == j.target || time.Since(tick) > time.Second {
				j.event(fmt.Sprintf("已处理 %d / %d 行，成功 %d 行", j.processed, j.target, j.succeeded))
				tick = time.Now()
			}
			j.mu.Unlock()
			if j.settings["disable_early_shutdown"] != true && pos+1 >= window && errorsInWindow > 0 &&
				float64(errorsInWindow)/float64(window) >= threshold {
				return fmt.Errorf("错误率达到停止阈值：%w", lastError)
			}
		}
		start += n
	}
	if output.table.Count == 0 && j.filtered > 0 && lastError == nil {
		j.mu.Lock()
		j.analysis = j.enrich(output.table.Summary(j.target))
		j.mu.Unlock()
		return errors.New("所有记录都被校验器过滤，请检查规则或关闭过滤后预览")
	}
	if output.table.Count == 0 {
		if lastError != nil {
			return lastError
		}
		return errors.New("未生成有效记录")
	}
	analysis := j.enrich(output.table.Summary(j.target))
	analysis["processors"] = slices.Sorted(maps.Keys(output.processors))
	if j.mode == "full" {
		j.update("正在写入 Parquet")
		if err := output.publish(ctx, analysis, merge); err != nil {
			return err
		}
	}
	j.mu.Lock()
	j.analysis = maps.Clone(analysis)
	j.mu.Unlock()
	return nil
}
