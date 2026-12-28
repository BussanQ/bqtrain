package native

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const trainingMarker = ".bqtrain-run"

// A path alone cannot identify a run. Its directory may have been moved
// and replaced since the last checkpoint event.
func ownsTrainingOutput(run M) bool {
	out, id := str(run, "output_dir"), str(run, "id")
	if run["legacy"] == true || !filepath.IsAbs(out) || id == "" {
		return false
	}
	if info, err := os.Lstat(out); err != nil || !info.IsDir() {
		return false
	}
	marker := join(out, trainingMarker)
	return nonemptyWeight(marker) && string(smallFile(marker)) == id
}

func nonemptyWeight(path string) bool {
	st, e := os.Lstat(path)
	return e == nil && st.Mode().IsRegular() && st.Size() > 0
}

func checkpointReady(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, e := os.Lstat(path)
	if e != nil || !info.IsDir() {
		return false
	}
	exists := func(name string) bool {
		return nonemptyWeight(join(path, name))
	}
	if !exists("bq_state.json") {
		return false
	}
	step := num(configAt(join(path, "bq_state.json")), "step")
	if step <= 0 || filepath.Base(path) != "checkpoint-"+strconv.Itoa(step) {
		return false
	}
	if exists("optimizer_state.safetensors") && obj(configAt(join(path, "bq_state.json")))["decision"] == true {
		return exists("trainer_state.json") && (exists("trainable.safetensors") || trainedWeights(path))
	}
	if exists("pytorch_lora_weights.safetensors") {
		return exists("optimizer.pt")
	}
	// A trainer checkpoint must contain the state needed to resume the
	// optimizer, not just weights usable for inference.
	mlx := exists("optimizer.safetensors")
	if !mlx && !(exists("optimizer.pt") && exists("scheduler.pt") && exists("trainer_state.json")) {
		return false
	}
	return trainedWeights(path)
}

func trainedWeights(path string) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	exists := func(name string) bool { return nonemptyWeight(join(path, name)) }
	if layaCheckpoint(path) {
		return true
	}
	if exists("unsloth_decision_config.json") {
		switch str(configAt(join(path, "unsloth_decision_config.json")), "layout") {
		case "clef":
			if !exists("joint_head_config.json") || !exists("joint_head.safetensors") {
				return false
			}
		case "d1":
			if !exists("kev_head.safetensors") || !exists("kev_config.json") {
				return false
			}
		default:
			return false
		}
	}
	if exists("adapter_config.json") {
		if cfg := configAt(join(path, "adapter_config.json")); cfg != nil {
			if cfg["lora_parameters"] != nil {
				return exists("adapters.safetensors")
			}
			return exists("adapter_model.safetensors")
		}
		return false
	}
	if !exists("config.json") {
		return false
	}
	if exists("model.safetensors") {
		return true
	}
	if !exists("model.safetensors.index.json") {
		return false
	}
	shards := obj(configAt(join(path, "model.safetensors.index.json"))["weight_map"])
	checked := map[string]bool{}
	for _, entry := range shards {
		name, _ := entry.(string)
		if !checked[name] && (!workspaceBaseName(name) || !strings.HasSuffix(name, ".safetensors") || !exists(name)) {
			return false
		}
		checked[name] = true
	}
	return len(checked) > 0
}

// Accept only checkpoints recorded by this workspace. In particular, never
// hand arbitrary optimizer or RNG state supplied by a client to a trainer.
func (s *Service) validateCheckpoint(path string, kind int, m M) error {
	invalid := errors.New("恢复需要当前工作区内已记录的完整检查点")
	row, err := one(s.db, `SELECT record AS run_json, config AS config_json FROM bq_train_runs
        WHERE media=? AND json_extract(record,'$.checkpoint_path')=?`, kind, path)
	if err != nil {
		return invalid
	}
	run, original := obj(row["run"]), obj(row["config"])
	out := str(run, "output_dir")
	dir, err := s.libraryDefaultDir("fineTunes", false)
	if err != nil {
		return invalid
	}
	defer dir.Close()
	if run["can_resume"] != true || filepath.Dir(out) != dir.Name() || filepath.Dir(path) != out ||
		!workspaceBaseName(filepath.Base(out)) ||
		path != filepath.Clean(path) {
		return invalid
	}
	if !ownsTrainingOutput(run) || !checkpointReady(path) {
		return invalid
	}
	if parent := str(m, "resumed_from_job_id"); parent != "" && parent != run["id"] {
		return invalid
	}
	model, steps := "model_name", "max_steps"
	if kind == 1 {
		model, steps = "base_model", "train_steps"
	}
	meta := configAt(join(path, "bq_state.json"))
	if meta["model"] != m[model] || run["model_name"] != m[model] ||
		num(m, steps) > 0 && num(m, steps) <= num(meta, "step") {
		return errors.New("恢复时请使用相同基座，且总步数应大于已完成步数")
	}
	if num(original, "world_size") > 1 || num(m, "world_size") > 1 {
		if num(original, "world_size") != num(m, "world_size") {
			return errors.New("恢复 DDP 检查点需要保持原进程数")
		}
	}
	for _, k := range []string{"model_family", "decision_head", "decision_head_width", "model_subfolder", "model_local_path", "training_type", "rl_method", "optim", "lora_rank", "lora_r", "lora_alpha", "target_modules", "use_lora", "use_dora", "use_rslora", "load_in_4bit", "is_dataset_audio", "is_dataset_image", "is_decision", "is_embedding"} {
		// Default-valued fields can be absent from an older record.
		if original[k] != nil && encode(m[k]) != encode(original[k]) {
			return fmt.Errorf("恢复时不能更换模型结构、训练类型或优化器：%s", k)
		}
	}
	if mlx := nonemptyWeight(join(path, "optimizer.safetensors")) || nonemptyWeight(join(path, "optimizer_state.safetensors")); kind == 0 &&
		mlx != (s.training.backend(m) == "mlx") {
		return errors.New("该检查点需要与原任务相同的训练后端")
	}
	m["resumed_from_job_id"] = run["id"]
	return nil
}

func (s *Service) trainingMetrics(id string, limit int) (M, error) {
	// Read one extra record to tell the live chart whether it needs older
	// history. Each sparse metric keeps its own steps, including evaluation.
	queryLimit := limit
	if limit > 0 {
		queryLimit++
	}
	cursor, err := s.db.Query(
		`SELECT step,point FROM bq_train_metrics WHERE id=? ORDER BY step DESC LIMIT ?`,
		id,
		queryLimit,
	)
	if err != nil {
		return nil, err
	}
	defer cursor.Close()
	series := M{}
	count := 0
	for cursor.Next() {
		if limit > 0 && count == limit {
			series["truncated"] = true
			break
		}
		var step int
		var data []byte
		if e := cursor.Scan(&step, &data); e != nil {
			return nil, e
		}
		var pt M
		if e := json.Unmarshal(data, &pt); e != nil {
			return nil, e
		}
		if count == 0 {
			series["last_step"] = step
		}
		count++
		series["first_step"] = step
		for _, key := range []string{"loss", "eval_loss", "lr", "grad_norm", "video_loss", "audio_loss"} {
			field, steps := key, key+"_steps"
			switch key {
			case "loss":
				steps = "steps"
			case "lr":
				field, steps = "learning_rate", "lr_step_history"
			case "eval_loss":
				steps = "eval_steps"
			}
			if value, ok := pt[field].(float64); ok {
				series[key] = append(list(series[key]), value)
				series[steps] = append(list(series[steps]), step)
			}
		}
		if rl := obj(pt["rl_metrics"]); len(rl) > 0 {
			rl["step"] = step
			series["rl"] = append(list(series["rl"]), rl)
		}
		for _, key := range []string{"epoch", "num_tokens"} {
			if pt[key] != nil && series["final_"+key] == nil {
				series["final_"+key] = pt[key]
			}
		}
	}
	if err = cursor.Err(); err != nil {
		return nil, err
	}
	for _, v := range series {
		if points, ok := v.([]any); ok {
			slices.Reverse(points)
		}
	}
	return series, nil
}

func checkTrainingFiles(run M) {
	out, checkpoint := str(run, "output_dir"), str(run, "checkpoint_path")
	owned := ownsTrainingOutput(run)
	if run["can_resume"] == true {
		switch {
		case !owned || filepath.Dir(checkpoint) != out:
			run["can_resume"] = false
			run["resume_blocked_reason"] = "检查点目录与原任务不匹配"
		case !checkpointReady(checkpoint):
			run["can_resume"] = false
			run["resume_blocked_reason"] = "检查点已移动或不完整"
		}
	}
	delete(run, "artifact_path")
	run["artifacts_available"] = false
	run["can_delete_artifacts"] = owned
	if !filepath.IsAbs(out) {
		return
	}
	if info, e := os.Lstat(out); e != nil || !info.IsDir() {
		return
	}
	// An interrupted save can leave only a checkpoint usable. Keep the
	// original output path for deletion, but open the actual weights.
	if run["diffusion"] == true {
		run["saved"] = false
		delete(run, "catalog_path")
		delete(run, "lora_path")
	}
	for _, dir := range []string{out, checkpoint} {
		if dir == "" || dir != out && filepath.Dir(dir) != out {
			continue
		}
		if dir == out && run["model_saved"] != true && run["legacy"] != true && run["status"] != "completed" &&
			run["status"] != "stopped" {
			continue
		}
		if run["diffusion"] == true {
			file := join(dir, "pytorch_lora_weights.safetensors")
			if !nonemptyWeight(file) {
				continue
			}
			run["lora_path"], run["catalog_path"], run["saved"] = file, file, true
		} else if !trainedWeights(dir) {
			continue
		}
		run["artifact_path"], run["artifacts_available"] = dir, true
		break
	}
}

func (s *Service) trainingHistory(r *http.Request, kind int, id string, m M) (any, error) {
	q := r.URL.Query()
	if id == "" && r.Method == "GET" {
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		if limit <= 0 {
			limit = 50
		}
		var total int
		if e := s.db.QueryRow("SELECT count(*) FROM bq_train_runs WHERE media=?", kind).Scan(&total); e != nil {
			return nil, e
		}
		data, e := rows(
			s.db,
			"SELECT record AS run_json FROM bq_train_runs WHERE media=? ORDER BY started DESC,rowid DESC LIMIT ? OFFSET ?",
			kind,
			min(limit, 1000),
			max(0, offset),
		)
		if e != nil {
			return nil, e
		}
		runs := make([]M, 0, len(data))
		for _, row := range data {
			run := obj(row["run"])
			checkTrainingFiles(run)
			runs = append(runs, run)
		}
		return M{"total": total, "runs": runs}, nil
	}
	if !jobKey.MatchString(id) {
		return nil, pass
	}
	t := &s.training
	if r.Method != "GET" {
		t.Lock()
		defer t.Unlock()
	}
	detail, e := one(
		s.db,
		"SELECT record AS run_json,config AS config_json FROM bq_train_runs WHERE id=? AND media=?",
		id,
		kind,
	)
	if e != nil {
		return nil, e
	}
	if r.Method == "GET" && q.Get("metrics_only") == "1" {
		return s.trainingMetrics(id, -1)
	}
	run := obj(detail["run"])
	checkTrainingFiles(run)
	if r.Method == "GET" && q.Get("summary_only") == "1" {
		return detail, nil
	}
	if r.Method == "GET" {
		metrics, e := s.trainingMetrics(id, -1)
		if e != nil {
			return nil, e
		}
		if kind == 1 {
			run["config"] = detail["config"]
			run["metric_history"] = metrics
			return run, nil
		}
		detail["metrics"] = metrics
		return detail, nil
	}
	if run["status"] == "running" {
		return nil, errors.New("请等待训练结束")
	}
	switch r.Method {
	case "PATCH":
		name := strings.TrimSpace(str(m, "display_name"))
		if len([]rune(name)) > 240 {
			return nil, errors.New("名称过长")
		}
		run["display_name"] = name
		// File availability is recomputed on read. Renaming a run while a
		// volume is offline must not permanently disable its checkpoints.
		_, e = s.db.Exec("UPDATE bq_train_runs SET record=json_set(record,'$.display_name',?) WHERE id=?", name, id)
		return run, e
	case "DELETE":
		deleted := false
		if q.Get("delete_artifacts") == "true" {
			if run["legacy"] == true {
				return nil, errors.New("旧记录仅可删除历史，产物请在原位置管理")
			}
			if t.busy() {
				return nil, errors.New("训练或导出期间不能删除产物")
			}
			dir, e := s.libraryDefaultDir("fineTunes", false)
			if e != nil && !os.IsNotExist(e) {
				return nil, e
			}
			if dir != nil {
				defer dir.Close()
				out := str(run, "output_dir")
				name := filepath.Base(out)
				if !workspaceBaseName(name) || join(dir.Name(), name) != out || run["can_delete_artifacts"] != true {
					return nil, errors.New("仅能删除当前工作区为此任务创建的目录")
				}
				e = s.removeModelFiles([]string{out}, "", func() error {
					info, err := dir.Lstat(name)
					if err != nil || !info.IsDir() {
						return errors.New("训练目录已变化")
					}
					marker, err := dir.ReadFile(join(name, trainingMarker))
					if err != nil || string(marker) != id {
						return errors.New("任务目录的归属已变化，已保留文件")
					}
					return dir.RemoveAll(name)
				})
				if e != nil {
					return nil, e
				}
				deleted = true
				s.invalidate()
			}
		}
		_, e = s.db.Exec("DELETE FROM bq_train_runs WHERE id=?", id)
		if j := t.jobs[kind]; j != nil && j.id == id && e == nil {
			t.jobs[kind] = nil
		}
		return M{"artifacts_deleted": deleted}, e
	}
	return nil, pass
}
