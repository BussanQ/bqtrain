package native

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"time"
)

// Score only a local, recorded Clef run. The short-lived model process emits
// logits. Validation, option selection and normalization remain in Go.
func (s *Service) scoreDecision(ctx context.Context, m M) (M, error) {
	id := str(m, "job_id")
	criteria := obj(m["criteria"])
	if !jobKey.MatchString(id) || len(encode(m)) > 64<<10 || len(criteria) < 2 || len(criteria) > 64 || len(obj(m["state"])) == 0 ||
		strings.TrimSpace(str(m, "instructions")) == "" {
		return nil, errors.New("请填写状态、问题和 2 至 64 项选项说明")
	}
	for key := range criteria {
		if strings.TrimSpace(key) == "" || strings.TrimSpace(str(criteria, key)) == "" {
			return nil, errors.New("选项名称和说明需要非空文本")
		}
	}
	t := &s.training
	t.Lock()
	if t.busy() {
		t.Unlock()
		return nil, errors.New("请先等待训练、导出或试用完成")
	}
	t.scoring = true
	t.Unlock()
	defer func() { t.Lock(); t.scoring = false; t.scorePID = 0; t.Unlock() }()
	row, err := one(s.db, "SELECT record AS run_json, config AS config_json FROM bq_train_runs WHERE id=? AND media=0", id)
	if err != nil {
		return nil, err
	}
	run, cfg := obj(row["run"]), obj(row["config"])
	checkTrainingFiles(run)
	dir := str(run, "artifact_path")
	if cfg["is_decision"] != true || dir == "" || run["can_delete_artifacts"] != true ||
		filepath.Dir(str(run, "output_dir")) != s.workspaceLocation("fineTunes") ||
		str(configAt(join(dir, "unsloth_decision_config.json")), "layout") != "clef" {
		return nil, errors.New("请选择本机已完成的 Clef 模型或适配器")
	}
	question := M{"type": "choice", "instructions": m["instructions"], "criteria": criteria}
	config := M{"model_name": dir, "max_seq_length": max(num(cfg, "max_seq_length"), 512), "state": m["state"], "question": question}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	result, err := s.runWorker(ctx, "decision", config, func(pid int) { t.Lock(); t.scorePID = pid; t.Unlock() }, nil)
	if err != nil {
		return nil, err
	}
	return decisionResult(obj(result["logits"]), criteria)
}

func decisionResult(logits, criteria M) (M, error) {
	if len(logits) != len(criteria) || len(logits) == 0 {
		return nil, errors.New("返回的选项数量不匹配")
	}
	top := math.Inf(-1)
	best := ""
	scores := map[string]float64{}
	for key := range criteria {
		value, ok := logits[key].(float64)
		if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, errors.New("选项分数无效")
		}
		scores[key] = value
		if value > top || value == top && key < best {
			top, best = value, key
		}
	}
	sum := 0.0
	for key, x := range scores {
		scores[key] = math.Exp(x - top)
		sum += scores[key]
	}
	for key := range scores {
		scores[key] /= sum
	}
	return M{"choice": best, "probabilities": scores}, nil
}
