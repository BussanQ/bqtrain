package native

import "errors"

// Estimate optimizer steps, not forward passes. Data-parallel workers
// split rows while tensor/pipeline/context workers share each example.
func trainStepGuidance(m M) (M, error) {
	for key, upper := range map[string]float64{"rows": 1 << 52, "batch_size": 65536, "accumulation": 65536, "data_parallel": 1024, "slice_start": 1 << 52, "slice_end": 1 << 52, "generations": 65536} {
		if err := validateRange(m, key, 0, upper, true); err != nil {
			return nil, err
		}
	}
	rows := num(m, "rows")
	size, acc, parallel := num(m, "batch_size"), num(m, "accumulation"), num(m, "data_parallel")
	if rows <= 0 || size < 1 || acc < 1 || parallel < 1 {
		return nil, errors.New("请先确认数据行数、批次大小、累积步数和数据并行数")
	}
	end := rows
	if m["slice_end"] != nil {
		end = min(rows, num(m, "slice_end")+1)
	}
	rows = end - num(m, "slice_start")
	if rows <= 0 {
		return nil, errors.New("所选切片没有训练样本，请检查起始行和结束行")
	}
	holdout := 0
	if m["holdout"] == true && rows > 1 {
		holdout = (rows + 9) / 10
		rows -= holdout
	}
	generations := max(1, num(m, "generations"))
	batch := size * acc * parallel
	if batch%generations != 0 {
		return nil, errors.New("有效批次须能被每个提示词的生成数整除")
	}
	batch /= generations
	passSteps := (rows + batch - 1) / batch
	// A bounded first run is a recommendation only. Never modify the draft,
	// checkpoint or a running job in response to a sizing request.
	suggested := max(30, min(passSteps, 3000))
	reason := "pass"
	if suggested > passSteps {
		reason = "floor"
	} else if suggested < passSteps {
		reason = "cap"
	}
	return M{
		"rows":            rows,
		"validation_rows": holdout,
		"batch":           batch,
		"pass_steps":      passSteps,
		"suggested":       suggested,
		"reason":          reason,
	}, nil
}
