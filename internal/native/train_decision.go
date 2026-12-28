package native

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func decisionLayout(dir string) string {
	if layaCheckpoint(dir) {
		return "laya"
	}
	if nonemptyWeight(join(dir, "joint_head.safetensors")) && nonemptyWeight(join(dir, "joint_head_config.json")) {
		return "clef"
	}
	if nonemptyWeight(join(dir, "kev_head.safetensors")) && nonemptyWeight(join(dir, "kev_config.json")) {
		return "d1"
	}
	return ""
}

// Do not accept server filesystem paths or URLs from inference clients.
func decisionPayload(m M) (M, error) {
	state := m["state"]
	if len(obj(state)) == 0 && len(list(state)) == 0 && strings.TrimSpace(str(m, "state")) == "" {
		return nil, errors.New("请填写待判断的状态")
	}
	qs := obj(m["questions"])
	if m["questions"] == nil {
		kind := str(m, "type")
		if kind == "" {
			kind = "choice"
		}
		qs = M{"question": M{"type": kind, "instructions": m["instructions"], "criteria": m["criteria"]}}
	}
	if len(qs) == 0 || len(qs) > 64 || len(encode(qs))+len(encode(state)) > 256<<10 {
		return nil, errors.New("请输入 1 至 64 个问题，状态和问题合计不超过 256 KiB")
	}
	out := M{}
	for name, raw := range qs {
		q := obj(raw)
		kind, instructions := str(q, "type"), strings.TrimSpace(str(q, "instructions"))
		if len(name) > 128 || strings.TrimSpace(name) == "" || instructions == "" {
			return nil, errors.New("问题名称和说明不能为空")
		}
		criteria := obj(q["criteria"])
		switch kind {
		case "choice":
			if len(criteria) < 2 || len(criteria) > 64 {
				return nil, errors.New("选择题需要 2 至 64 个选项")
			}
		case "score":
			levels := list(q["criteria"])
			if len(levels) < 2 || len(levels) > 10 {
				return nil, errors.New("评分需要 2 至 10 个等级")
			}
			for _, value := range levels {
				if v, ok := value.(string); !ok || strings.TrimSpace(v) == "" {
					return nil, errors.New("请填写每个等级的说明")
				}
			}
		case "noul":
			if q["criteria"] != nil {
				if _, ok := q["criteria"].(M); !ok {
					return nil, errors.New("判断标准应为可选的 true、false 说明")
				}
				for k := range criteria {
					if k != "true" && k != "false" {
						return nil, errors.New("判断题只接受 true 和 false")
					}
				}
			}
		default:
			return nil, errors.New("问题类型应为 choice、score 或 noul")
		}
		for k := range criteria {
			if strings.TrimSpace(k) == "" || strings.TrimSpace(str(criteria, k)) == "" {
				return nil, errors.New("请填写每个选项的名称和说明")
			}
		}
		out[name] = M{"type": kind, "instructions": instructions, "criteria": q["criteria"]}
	}
	request := M{"state": state, "questions": out}
	for key, prefix := range map[string]string{"images": "data:image/", "audio": "data:audio/"} {
		if m[key] == nil {
			continue
		}
		parts := list(m[key])
		if parts == nil || len(parts) > 8 || len(encode(parts)) > 32<<20 {
			return nil, errors.New("请使用 8 个以内的内嵌媒体文件")
		}
		for _, raw := range parts {
			url, _ := raw.(string)
			mime, body, ok := strings.Cut(url, ";base64,")
			if !ok || body == "" || !strings.HasPrefix(mime, prefix) {
				return nil, errors.New("只接受 base64 编码的内嵌图片或音频")
			}
			if _, err := base64.StdEncoding.DecodeString(body); err != nil {
				return nil, errors.New("媒体编码无效")
			}
		}
		request[key] = parts
	}
	return request, nil
}

func (s *Service) scoreDecision(ctx context.Context, m M) (M, error) {
	id := str(m, "job_id")
	if !jobKey.MatchString(id) {
		return nil, errors.New("请选择本机已完成的决策训练")
	}
	row, err := one(s.db, "SELECT record AS run_json,config AS config_json FROM bq_train_runs WHERE id=? AND media=0", id)
	if err != nil {
		return nil, err
	}
	run, cfg := obj(row["run"]), obj(row["config"])
	checkTrainingFiles(run)
	dir := str(run, "artifact_path")
	if cfg["is_decision"] != true || dir == "" || run["can_delete_artifacts"] != true ||
		filepath.Dir(str(run, "output_dir")) != s.workspaceLocation("fineTunes") ||
		decisionLayout(dir) == "" {
		return nil, errors.New("请选择本机已完成的结构化决策模型或适配器")
	}
	return s.decide(ctx, m, dir, max(num(cfg, "max_seq_length"), 512))
}

func (s *Service) decide(ctx context.Context, m M, dir string, length int) (M, error) {
	config, err := decisionPayload(m)
	if err != nil {
		return nil, err
	}
	layout := decisionLayout(dir)
	if layout == "" {
		return nil, errors.New("未找到 Laya、Clef 或 d1 权重")
	}
	if layout == "laya" && (len(list(m["images"])) > 0 || len(list(m["audio"])) > 0) {
		return nil, errors.New("Laya 仅支持文本状态")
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
	config["model_name"], config["layout"], config["max_seq_length"] = dir, layout, length
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	result, err := s.runWorker(ctx, "decision", config, func(pid int) { t.Lock(); t.scorePID = pid; t.Unlock() }, nil)
	if err != nil {
		return nil, err
	}
	answers := obj(result["answers"])
	questions := obj(config["questions"])
	if len(answers) == 0 && len(questions) == 1 {
		for name, q := range questions {
			a, e := typedDecision(obj(result["logits"]), obj(q))
			if e != nil {
				return nil, e
			}
			answers[name] = a
		}
	}
	if err = checkDecisionAnswers(questions, answers); err != nil {
		return nil, err
	}
	response := M{"answers": answers, "layout": layout}
	if m["questions"] == nil {
		response = obj(answers["question"])
	}
	if usage := decisionUsage(result); usage != nil {
		response["usage"] = usage
	}
	return response, nil
}

func typedDecision(logits, question M) (M, error) {
	kind := str(question, "type")
	criteria := obj(question["criteria"])
	switch kind {
	case "score":
		criteria = M{}
		for index, v := range list(question["criteria"]) {
			criteria[strconv.Itoa(index)] = v
		}
	case "noul":
		criteria = M{"true": true, "false": false}
	}
	a, err := decisionResult(logits, criteria)
	if err != nil {
		return nil, err
	}
	best := str(a, "choice")
	p := a["probabilities"].(map[string]float64)
	a["type"] = kind
	a["confidence"] = p[best]
	a["answer"] = best
	if kind == "noul" {
		delete(a, "choice")
		a["noul"] = p["true"]
		a["answer"] = p["true"] >= 0.5
	}
	if kind == "score" {
		delete(a, "choice")
		a["legend"] = criteria
		value := 0.0
		for i := range len(criteria) {
			value += float64(i) * p[strconv.Itoa(i)]
		}
		a["score"] = value
		a["answer"] = math.Round(value)
	}
	return a, nil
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
