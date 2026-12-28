package native

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Keep selectors private. The API uses contiguous indices relative to the
// devices visible to this instance, even if CUDA_VISIBLE_DEVICES was reordered.
func trainingDevice(parent context.Context) (string, []M, []string) {
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		return "mlx", []M{}, nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	mask, restricted := os.LookupEnv("CUDA_VISIBLE_DEVICES")
	if !restricted || mask != "" && mask != "-1" {
		out, e := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=index,uuid,name,memory.total,memory.free", "--format=csv,noheader,nounits").
			Output()
		if e == nil {
			cards, ids := visibleGPUs(string(out), mask, restricted)
			if len(cards) > 0 {
				return "cuda", cards, ids
			}
		}
	}
	return "cpu", []M{}, nil
}

func visibleGPUs(csv, mask string, restricted bool) ([]M, []string) {
	type adapter struct {
		index, uuid, name string
		stats             M
	}
	var hardware []adapter
	for _, row := range strings.Split(strings.TrimSpace(csv), "\n") {
		cells := strings.Split(row, ",")
		if len(cells) != 5 && len(cells) != 8 && len(cells) != 9 {
			continue
		}
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if _, err := strconv.ParseUint(cells[0], 10, 32); err != nil || !strings.HasPrefix(cells[1], "GPU-") {
			continue
		}
		stats := M{}
		total, totalErr := strconv.ParseFloat(cells[3], 64)
		free, freeErr := strconv.ParseFloat(cells[4], 64)
		if totalErr == nil && total > 0 && !math.IsInf(total, 0) {
			stats["total_gb"], stats["vram_total_gb"], stats["memory_total_gb"] = total/1024, total/1024, total/1024
			validFree := freeErr == nil && free >= 0 && free <= total
			if validFree {
				stats["free_gb"], stats["vram_free_gb"] = free/1024, free/1024
			}
			used, validUsed := total-free, validFree
			if len(cells) == 9 {
				// The driver can reserve memory separately from used and free.
				n, err := strconv.ParseFloat(cells[8], 64)
				used, validUsed = n, err == nil && n >= 0 && n <= total
			}
			if validUsed {
				stats["vram_used_gb"], stats["vram_utilization_pct"] = used/1024, used/total*100
			}
		}
		if len(cells) >= 8 {
			for i, k := range []string{"gpu_utilization_pct", "temperature_c", "power_draw_w"} {
				if v, err := strconv.ParseFloat(cells[5+i], 64); err == nil && v >= 0 && !math.IsInf(v, 0) && (i != 0 || v <= 100) {
					stats[k] = v
				}
			}
		}
		hardware = append(hardware, adapter{cells[0], cells[1], cells[2], stats})
	}
	var targets []string
	if restricted {
		targets = strings.Split(mask, ",")
	} else {
		for _, card := range hardware {
			targets = append(targets, card.uuid)
		}
	}
	cards := []M{}
	var ids []string
	seen := map[string]bool{}
	for _, target := range targets {
		target = strings.TrimSpace(target)
		var match adapter
		for _, card := range hardware {
			if target == card.index || strings.HasPrefix(target, "GPU-") && strings.HasPrefix(card.uuid, target) {
				if match.uuid != "" {
					return cards, ids
				} // ambiguous UUID prefix
				match = card
			}
		}
		if strings.HasPrefix(target, "MIG-") && len(hardware) > 0 {
			// A partition is only addressable by its supplied identifier.
			// Do not substitute a physical card or report the whole GPU's memory.
			match = adapter{name: "NVIDIA MIG", uuid: target}
		}
		if match.uuid == "" || seen[match.uuid] {
			break
		}
		seen[match.uuid] = true
		cards = append(cards, M{"index": len(ids), "name": match.name})
		for k, v := range match.stats {
			cards[len(cards)-1][k] = v
		}
		ids = append(ids, target)
	}
	return cards, ids
}

// Hardware monitoring refreshes memory and utilization, never the launch
// mapping. A changed or inaccessible system inventory cannot reorder a job.
func (t *trainingState) liveCards(parent context.Context) []M {
	if cards := t.sampleCUDA(parent); cards != nil {
		return cards
	}
	return t.cards
}

// A launch-time inventory is useful for planning, but its free/used readings
// cannot be presented as current when a probe fails or has no live provider.
func (t *trainingState) monitorCards(parent context.Context) []M {
	if cards := t.sampleCUDA(parent); cards != nil {
		return cards
	}
	cards := make([]M, 0, len(t.cards))
	for _, card := range t.cards {
		static := M{"index": card["index"], "name": card["name"]}
		for _, k := range []string{"total_gb", "memory_total_gb", "vram_total_gb"} {
			if card[k] != nil {
				static[k] = card[k]
			}
		}
		cards = append(cards, static)
	}
	return cards
}

func (t *trainingState) sampleCUDA(parent context.Context) []M {
	if t.device != "cuda" {
		return nil
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	query := "--query-gpu=index,uuid,name,memory.total,memory.free,utilization.gpu,temperature.gpu,power.draw,memory.used"
	out, e := exec.CommandContext(ctx, "nvidia-smi", query, "--format=csv,noheader,nounits").Output()
	if e == nil {
		cards, _ := visibleGPUs(string(out), strings.Join(t.gpuSelectors, ","), true)
		if len(cards) == len(t.cards) {
			return cards
		}
	}
	return nil
}

func (t *trainingState) backend(m M) string {
	if str(m, "training_backend") == "cpu" {
		return "cpu"
	}
	if m["is_decision"] == true && str(m, "decision_head") != "" {
		return t.device
	}
	if t.device == "mlx" &&
		(str(m, "training_backend") == "cpu" || str(m, "parallel_mode") == "ddp" || str(m, "model_family") != "" || str(m, "rl_method") != "" || m["is_embedding"] == true || m["is_decision"] == true || m["is_dataset_audio"] == true || m["is_dataset_image"] == true) {
		return "cpu"
	}
	return t.device
}

func (t *trainingState) plan(m M) (M, error) {
	if requested := str(m, "training_backend"); requested != "" && requested != "auto" &&
		requested != "cpu" && requested != t.device {
		return nil, errors.New("当前设备无法使用选择的训练后端")
	}
	mode := str(m, "parallel_mode")
	if m["num_gpus"] != nil && str(m, "base_model") != "" {
		if err := validateRange(m, "num_gpus", 1, 64, true); err != nil {
			return nil, err
		}
		n := num(m, "num_gpus")
		if n > 1 {
			if !isAccelerator(t.backend(m)) || n > len(t.cards) {
				return nil, errors.New("可用加速卡数不足")
			}
			if mode != "" && mode != "auto" && mode != "ddp" {
				return nil, errors.New("多卡扩散训练需要 DDP")
			}
			mode = "ddp"
			if m["gpu_ids"] == nil {
				copy := M{}
				for k, v := range m {
					copy[k] = v
				}
				ids := make([]any, n)
				for i := range ids {
					ids[i] = float64(i)
				}
				copy["gpu_ids"] = ids
				m = copy
			} else if len(list(m["gpu_ids"])) != n {
				return nil, errors.New("加速卡数与选择的 GPU 编号不符")
			}
		}
	}
	ddp := distributedMode(mode)
	advanced := ddp && mode != "ddp"
	if advanced && !isAccelerator(t.backend(m)) {
		return nil, errors.New("所选策略需要支持 Unsloth 的多显卡环境")
	}
	if !ddp && mode != "" && mode != "auto" && mode != "single" && mode != "layer_split" && mode != "device_map" {
		return nil, errors.New("当前运行环境不支持该并行模式")
	}
	split := mode == "layer_split" || mode == "device_map"
	ids, ok := m["gpu_ids"].([]any)
	if !ok && m["gpu_ids"] != nil {
		return nil, errors.New("请用列表指定 GPU 编号")
	}
	used := map[int]bool{}
	for _, v := range ids {
		n, ok := v.(float64)
		if !ok || math.Trunc(n) != n || n < 0 || n >= float64(len(t.cards)) || used[int(n)] {
			return nil, errors.New("无效或重复的 GPU 编号")
		}
		used[int(n)] = true
	}
	if t.backend(m) == "cpu" && len(ids) > 0 {
		return nil, errors.New("CPU 模式不能选择加速卡")
	}
	if len(ids) == 0 && len(t.cards) > 0 && isAccelerator(t.backend(m)) {
		ids = []any{float64(0)}
		if split || ddp {
			for i := 1; i < len(t.cards); i++ {
				ids = append(ids, float64(i))
			}
		}
	}
	if split && len(ids) < 2 {
		return nil, errors.New("分层切分至少需要两张可见的 GPU")
	}
	if (ddp || len(ids) > 1) &&
		(mode == "single" || str(m, "rl_method") != "" || str(m, "model_family") != "" && mode != "ddp" || m["is_embedding"] == true || m["is_decision"] == true || m["is_dataset_audio"] == true) {
		return nil, errors.New("所选训练方式只能使用一张 GPU")
	}
	backend := t.backend(m)
	world := 1
	warnings := []string{}
	dist := ""
	switch {
	case ddp:
		if str(m, "qat_scheme") != "" ||
			str(m, "lora_base_precision") != "" && str(m, "lora_base_precision") != "default" ||
			str(m, "full_finetuning_precision") != "" && str(m, "full_finetuning_precision") != "default" ||
			m["offload_layers"] != nil && m["offload_layers"] != float64(0) ||
			gguf(str(m, "model_name")) ||
			str(m, "model_format") == "gguf" ||
			str(m, "gguf_variant") != "" {
			return nil, errors.New("DDP 不支持 GGUF、额外低精度设置或层卸载")
		}
		if isAccelerator(backend) {
			world = len(ids)
			dist = collective(backend)
			if world < 2 {
				return nil, errors.New("多进程训练至少需要两张可见的 GPU")
			}
		} else {
			dist = "Gloo"
			world = 2
			if v := m["cpu_processes"]; v != nil {
				n, ok := v.(float64)
				if !ok || math.Trunc(n) != n {
					return nil, errors.New("DDP 进程数必须是整数")
				}
				world = int(n)
			}
			if world < 2 || world > cpuRankLimit() {
				return nil, errors.New("无效的 CPU DDP 进程数")
			}
		}
		if !advanced {
			warnings = append(warnings, "DDP 的每个进程都加载完整基座，需为每个进程预留模型内存。")
		}
	case len(ids) > 1:
		mode = "layer_split"
	default:
		mode = "single"
	}
	if backend == "cpu" && m["load_in_4bit"] == true {
		warnings = append(warnings, "CPU 将使用未量化的基础模型，可能需要更多内存。")
	}
	l, e := parseLayout(mode, str(m, "parallel_spec"), world)
	if e != nil {
		return nil, e
	}
	info := localTrainingInfo(m)
	if e = l.validate(info, m); e != nil {
		return nil, e
	}
	notes := []string{"Go 将启动独立计算进程，使用 " + strings.ToUpper(backend)}
	estimate := parallelEstimate(info, m, max(world, len(ids)))
	if estimate != nil {
		notes = append(notes, "按模型结构粗估权重和全量优化状态，不含激活值、缓存和运行库开销。")
	}
	modes := t.capabilities()["modes"].([]M)
	for _, candidate := range modes {
		if candidate["mode"] == "ep" && info != nil && expertCount(info) == 0 {
			candidate["available"] = false
			candidate["reason"] = "未检测到 MoE 专家"
		}
	}
	return M{
		"spec": l.Spec, "data_parallel_size": l.Data, "is_moe": expertCount(info) > 0, "estimate": estimate, "modes": modes,
		"mode": mode, "launcher": "go", "backend": backend, "world_size": world, "distributed_backend": dist,
		"gpu_ids": ids, "warnings": warnings, "notes": notes,
	}, nil
}

func (t *trainingState) capabilities() M {
	multi := len(t.cards) > 1
	ddp := multi || !isAccelerator(t.device) && cpuRankLimit() >= 2
	modes := []M{
		{"mode": "auto", "available": true},
		{"mode": "single", "available": true},
		{"mode": "layer_split", "available": multi, "min_gpus": 2},
		{"mode": "ddp", "available": ddp, "min_gpus": 2},
	}
	for _, mode := range advancedParallel {
		item := M{"mode": mode, "available": multi && isAccelerator(t.device), "min_gpus": 2}
		if item["available"] == false {
			item["reason"] = "需要支持 Unsloth 并行训练的多显卡环境"
		}
		modes = append(modes, item)
	}
	return M{
		"platform":            runtime.GOOS,
		"device":              t.device,
		"gpus":                t.cards,
		"modes":               modes,
		"distributed_backend": collective(t.device),
		"multi_process":       ddp,
		"max_cpu_processes":   cpuRankLimit(),
	}
}

// The caller cannot expand or replace a CUDA mask inherited by the desktop.
// Resolve selected logical indices in Go before any Python library is imported.
func (t *trainingState) workerDevices(payload M) (string, error) {
	plan, err := t.plan(payload)
	if err != nil {
		return "", err
	}
	var mask []string
	for _, id := range list(plan["gpu_ids"]) {
		i := int(id.(float64))
		if i >= len(t.gpuSelectors) {
			return "", errors.New("GPU 列表已变化，请重新选择")
		}
		mask = append(mask, t.gpuSelectors[i])
	}
	if len(mask) == 0 {
		return "", errors.New("未找到可见的 GPU")
	}
	return strings.Join(mask, ","), nil
}
