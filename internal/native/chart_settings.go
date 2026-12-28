package native

import (
	"errors"
	"net/http"
)

const chartSettingsKey = "bq_training_charts"

func defaultChartSettings() M {
	out := M{"window": 0, "smoothing": 0.8, "raw": true, "smooth": false, "average": false}
	for _, k := range []string{"loss", "lr", "grad_norm"} {
		out[k] = M{"log": false, "clip": 0}
	}
	return out
}
func chartPreferences(m M) (M, error) {
	bad := errors.New("请检查图表范围、平滑系数和坐标设置")
	out := defaultChartSettings()
	if validateRange(m, "window", 0, 1000000, true) != nil || validateRange(m, "smoothing", 0, 0.99, false) != nil {
		return nil, bad
	}
	for k, v := range m {
		switch k {
		case "window", "smoothing":
			if v == nil {
				return nil, bad
			}
		case "raw", "smooth", "average":
			if _, ok := v.(bool); !ok {
				return nil, bad
			}
		case "loss", "lr", "grad_norm":
			config := obj(v)
			if _, ok := config["log"].(bool); !ok || len(config) != 2 || config["clip"] == nil ||
				validateRange(config, "clip", 0, 99, true) != nil {
				return nil, bad
			}
			if n := num(config, "clip"); n != 0 && n != 95 && n != 99 {
				return nil, bad
			}
		default:
			return nil, bad
		}
		out[k] = v
	}
	if out["raw"] != true && out["smooth"] != true {
		return nil, errors.New("至少显示原始损失或平滑损失")
	}
	return out, nil
}
func (s *Service) trainingCharts(r *http.Request, m M) (M, error) {
	if !s.owner() {
		return nil, noAccess
	}
	switch r.Method {
	case "GET":
		prefs, e := chartPreferences(obj(s.get(chartSettingsKey, nil)))
		if e != nil {
			return defaultChartSettings(), nil
		}
		return prefs, nil
	case "PUT":
		prefs, e := chartPreferences(m)
		if e != nil {
			return nil, e
		}
		return prefs, s.set(chartSettingsKey, prefs)
	}
	return nil, pass
}
