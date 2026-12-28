package native

import (
	"maps"
	"math"
	"slices"
	"strings"
)

// Offload reports are ephemeral, per rank. Keep one immutable, bounded
// sample per worker. Never persist model paths, raw driver diagnostics, or
// arbitrary library data in history or publish it to the UI.
func offloadFields(raw M, names string) M {
	out := M{}
	for _, key := range strings.Fields(names) {
		if v, ok := raw[key].(float64); ok && v >= 0 && v < 1<<60 {
			out[key] = v
		}
	}
	return out
}

func offloadIndex(value any) (int, bool) {
	f, ok := value.(float64)
	if !ok || f < 0 || f >= 4096 || math.Trunc(f) != f {
		return 0, false
	}
	return int(f), true
}

func (j *trainingJob) recordOffload(event M) {
	// The process group assigns a Go int. Ignore self-reported JSON ranks
	// in single-process jobs.
	rank, _ := event["rank"].(int)
	if rank < 0 || rank >= max(1, num(j.plan, "world_size")) {
		return
	}
	step := num(event, "step")
	if step < 0 || step < num(j.offload[rank], "step") {
		return
	}
	if j.offload == nil {
		j.offload = map[int]M{}
	}
	devices := list(j.plan["gpu_ids"])
	groups := []M{}
	count := 0
	for _, v := range list(event["groups"]) {
		if len(groups) >= 32 || count >= 4096 {
			break
		}
		raw := obj(v)
		group := offloadFields(
			raw,
			"total_layers prefetch_depth ram_bytes host_bytes pinned_bytes pool_bytes disk_layers disk_bytes",
		)
		for _, key := range []string{"timing", "auto_depth", "depth_settled"} {
			if b, ok := raw[key].(bool); ok {
				group[key] = b
			}
		}
		if i, ok := offloadIndex(raw["current"]); ok {
			group["current"] = i
		}
		group["window"] = offloadFields(
			obj(raw["window"]),
			"copies copy_ms copy_bytes wire_bytes stall_ms compute_ms layers disk_reads disk_read_bytes disk_read_ms disk_wait_ms",
		)
		positions := []M{}
		seen := map[int]bool{}
		for _, p := range list(raw["positions"]) {
			if count >= 4096 {
				break
			}
			item := obj(p)
			index, ok := offloadIndex(item["index"])
			if !ok || seen[index] {
				continue
			}
			seen[index] = true
			state := str(item, "state")
			switch state {
			case "host", "gpu", "copying", "held", "disk", "reading":
			default:
				state = "unknown"
			}
			row := M{"index": index, "state": state}
			if local, ok := offloadIndex(item["device"]); ok && local < len(devices) {
				if physical, ok := offloadIndex(devices[local]); ok {
					row["device"] = physical
				}
			}
			positions = append(positions, row)
			count++
		}
		if len(positions) > 0 {
			group["positions"] = positions
			groups = append(groups, group)
		}
	}
	if len(groups) == 0 {
		count = max(0, min(num(event, "layers"), 4096))
	}
	j.offload[rank] = M{
		"rank":      rank,
		"step":      step,
		"groups":    groups,
		"layers":    count,
		"optimizer": event["optimizer"] == true,
	}
}

func (j *trainingJob) offloadSnapshot() M {
	ranks := []M{}
	total := 0
	optimizer := false
	for _, rank := range slices.Sorted(maps.Keys(j.offload)) {
		report := j.offload[rank]
		total += num(report, "layers")
		optimizer = optimizer || report["optimizer"] == true
		ranks = append(ranks, report)
	}
	return M{"job_id": j.id, "active": total > 0 || optimizer, "layers": total, "optimizer": optimizer, "ranks": ranks}
}
