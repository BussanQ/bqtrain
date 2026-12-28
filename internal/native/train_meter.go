package native

import (
	"bytes"
	"math"
	"regexp"
	"strconv"
	"time"
)

// tqdm uses CR for in-place updates. Separate those lines from JSON events
// so a long download cannot delay the first visible status until a newline.
func splitTrainingLines(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		return i + 1, data[:i], nil
	}
	if atEOF && len(data) != 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

// Numeric advisory data only. Never forward repository names, file paths,
// URLs, message text or control sequences from the progress bar.
var byteMeter = regexp.MustCompile(
	`\|\s*([0-9]+(?:\.[0-9]+)?)\s*([kKMGT]?i?)(?:B)?\s*/\s*([0-9]+(?:\.[0-9]+)?)\s*([kKMGT]?i?)(?:B)?\s*\[[^]\r\n]{0,80},\s*([0-9]+(?:\.[0-9]+)?)\s*([kKMGT]?i?)B/s\s*\]`,
)

func barValue(v, unit string) float64 {
	n, _ := strconv.ParseFloat(v, 64)
	switch unit {
	case "K", "k":
		return n * 1000
	case "M":
		return n * 1e6
	case "G":
		return n * 1e9
	case "T":
		return n * 1e12
	case "Ki", "ki":
		return n * 1024
	case "Mi":
		return n * (1 << 20)
	case "Gi":
		return n * (1 << 30)
	case "Ti":
		return n * (1 << 40)
	}
	return n
}
func trainingMeter(line string) M {
	if len(line) > 2048 {
		return nil
	}
	match := byteMeter.FindStringSubmatch(line)
	if len(match) != 7 {
		return nil
	}
	done, total, speed := barValue(match[1], match[2]), barValue(match[3], match[4]), barValue(match[5], match[6])
	if total <= 0 || total > 1<<52 || done > total || speed <= 0 || speed > 1<<52 {
		return nil
	}
	return M{
		"event":            "byte_meter",
		"bytes_done":       int64(done),
		"bytes_total":      int64(total),
		"bytes_per_second": speed,
		"eta_seconds":      math.Ceil((total - done) / speed),
	}
}

func (j *trainingJob) measureRate(now time.Time, step int) {
	if j.trainingStart.IsZero() {
		j.trainingStart = now
	}
	trainingTime := now.Sub(j.trainingStart).Seconds()
	j.details["elapsed_seconds"] = max(0, now.Unix()-j.started)
	trained := step - num(j.details, "initial_step")
	if trained <= 0 || trainingTime < 0.25 {
		return
	}
	rate := float64(trained) / trainingTime
	j.details["steps_per_second"] = rate
	if total := num(j.details, "total_steps"); total > 0 {
		j.details["eta_seconds"] = float64(max(0, total-step)) / rate
	}
}
