package native

type recipeTokenKey struct{}
type recipeTokens struct {
	Known         bool
	Input, Output int
}
type recipeMeasure struct {
	Rows, Measured, Input, Output, Invalid, Filtered int
}

// Callers hold j.mu while workers or status readers share the map.
func (j *recipeJob) measure(key string) *recipeMeasure {
	if j.metrics == nil {
		j.metrics = map[string]*recipeMeasure{}
	}
	if j.metrics[key] == nil {
		j.metrics[key] = &recipeMeasure{}
	}
	return j.metrics[key]
}

// Sum every tool round for one generated cell before averaging across rows.
// When providers omit usage, leave the measurements absent instead of
// reporting that those cells consumed zero tokens.
func (j *recipeJob) enrich(analysis M) M {
	analysis["filtered_rows"], analysis["failed_rows"] = j.filtered, j.failed
	stats, _ := analysis["column_statistics"].([]M)
	checks := []M{}
	for _, column := range j.plan.Columns {
		key := column.Name
		v := j.metrics[key]
		if column.Kind == "validation" && v != nil {
			checks = append(
				checks,
				M{"column_name": key, "checked": v.Rows, "invalid": v.Invalid, "filtered": v.Filtered},
			)
		}
		for _, row := range stats {
			if str(row, "column_name") != key {
				continue
			}
			row["column_type"] = column.Kind
			if v != nil && v.Measured > 0 {
				row["token_rows"] = v.Measured
				row["avg_input_tokens"] = float64(v.Input) / float64(v.Measured)
				row["avg_output_tokens"] = float64(v.Output) / float64(v.Measured)
			}
		}
	}
	analysis["validation"] = checks
	return analysis
}
