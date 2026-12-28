package native

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

type bounds struct{ min, max int64 }

// Mirror the numeric fields in LoadRequest and ModelLauncher. JSON numbers
// arrive as float64. Reject fractional values before converting to decimal.
var loadLimits = map[string]bounds{
	"idle_seconds": {0, 604800},
	"n_ctx":        {0, 1 << 24}, "max_seq_length": {0, 1 << 24}, "n_parallel": {1, 64},
	"n_batch": {1, 65536}, "n_ubatch": {1, 65536}, "ctx_checkpoints": {0, 256},
	"cache_ram": {-1, 1048576}, "reasoning_budget": {-1, math.MaxInt32},
	"spec_draft_n_max": {1, 16}, "engine_seed": {0, math.MaxInt32},
	"gpu_layers": {-1, math.MaxInt32}, "n_cpu_moe": {0, math.MaxInt32},
}

func validateNumbers(m M) error {
	if err := validateMLXFlags(m); err != nil {
		return err
	}
	for k, b := range loadLimits {
		if m[k] == nil {
			continue
		}
		var n float64
		switch v := m[k].(type) {
		case int:
			n = float64(v)
		case int64:
			n = float64(v)
		case float64:
			n = v
		default:
			return fmt.Errorf("%s 需要整数", k)
		}
		if n != math.Trunc(n) || n < float64(b.min) || n > float64(b.max) {
			return fmt.Errorf("%s 应为 %d 至 %d 之间的整数", k, b.min, b.max)
		}
	}
	if num(m, "n_batch") > 0 && num(m, "n_ubatch") > num(m, "n_batch") {
		return errors.New("物理微批次不能超过逻辑批次")
	}
	for _, k := range []string{"gpu_ids", "tensor_split", "llama_extra_args"} {
		if m[k] != nil && list(m[k]) == nil {
			return fmt.Errorf("%s 需要数组", k)
		}
	}
	for _, k := range []string{"gpu_ids", "tensor_split"} {
		seen := map[float64]bool{}
		positive := false
		for _, v := range list(m[k]) {
			n, ok := v.(float64)
			if !ok || n < 0 || math.IsNaN(n) || n > math.MaxFloat32 {
				return errors.New("GPU 配置无效")
			}
			if k == "gpu_ids" {
				if math.Trunc(n) != n || n > math.MaxInt32 || seen[n] {
					return errors.New("GPU 编号必须为不重复的非负整数")
				}
				seen[n] = true
			}
			positive = positive || n > 0
		}
		if k == "tensor_split" && len(list(m[k])) > 0 && !positive {
			return errors.New("显存分配比例之和必须为正数")
		}
	}
	return nil
}

var extraInts = map[string]bounds{
	"--seed": {-1, math.MaxUint32}, "--threads": {-1, math.MaxInt32}, "-t": {-1, math.MaxInt32},
	"--threads-batch": {-1, math.MaxInt32}, "--prio": {-1, 3}, "--top-k": {0, math.MaxInt32},
	"--batch-size": {
		1,
		65536,
	}, "--ubatch-size": {1, 65536}, "--cache-reuse": {0, math.MaxInt32}, "--main-gpu": {0, math.MaxInt32},
}

// Parse values according to their flag. A dash is never accepted as a new
// option in a value position. Scaled LoRA accepts a signed multiplier.
func extraValue(flag string, index int, v string) (string, error) {
	invalid := fmt.Errorf("%s 参数值无效", flag)
	if v == "" || strings.ContainsAny(v, "\r\n\x00") {
		return "", invalid
	}
	if b, ok := extraInts[flag]; ok {
		n, e := strconv.ParseInt(v, 10, 64)
		if e != nil || n < b.min || n > b.max {
			return "", invalid
		}
		return strconv.FormatInt(n, 10), nil
	}
	switch flag {
	case "--lora-scaled":
		if index == 0 {
			return v, nil
		}
	case "--temp", "--top-p", "--min-p", "--repeat-penalty", "--rope-scale", "--rope-freq-base", "--rope-freq-scale":
	default:
		if strings.HasPrefix(v, "-") {
			return "", invalid
		}
		return v, nil
	}
	n, e := strconv.ParseFloat(v, 64)
	if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > math.MaxFloat32 ||
		flag != "--lora-scaled" && n < 0 || (flag == "--top-p" || flag == "--min-p") && n > 1 ||
		strings.HasPrefix(flag, "--rope-") && n == 0 {
		return "", invalid
	}
	return strconv.FormatFloat(n, 'f', -1, 64), nil
}
