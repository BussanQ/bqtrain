package native

import (
	"maps"
	"os"

	"github.com/shirou/gopsutil/v4/mem"

	"bqtrain/internal/engines"
)

// Inventory uses the model's saved options. A resident retains its actual
// launch estimate even if the user changes the next launch profile later.
func (s *Service) pickerMemory(v weight, info, prefs M, engine string) M {
	opts := M{}
	maps.Copy(opts, prefs)
	if dtype := str(opts, "kv_cache_dtype"); dtype != "" {
		opts["cache_type_kv"] = dtype
	}
	if engine == "splash" {
		var draft weight
		if family, e := checkSplash(v, info, opts); e == nil {
			draft, _ = s.localDraft(family, str(opts, "splash_draft"))
		}
		return splashEstimate(v, draft, opts)
	}
	if engines.Server(engine) {
		return managedEstimate(v, info, opts)
	}
	if base, _ := v.adapterBase(); base != "" {
		if original, ok := checkpointWeight(base, "custom", "", ""); ok && !original.partial {
			v.size += original.size
		} else {
			opts["missing_base"] = true
		}
	}
	var draftBytes int64
	if id := str(opts, "spec_draft_model"); id != "" {
		if v.format == "gguf" {
			if file, e := os.Stat(id); e == nil && file.Mode().IsRegular() {
				draftBytes = file.Size()
			}
		} else if draft, ok := s.checkpoint(id, ""); ok && !draft.partial {
			draftBytes = draft.size
			v.size += draftBytes
		}
	}
	plan := estimate(v, info, opts)
	if engine == "mlx-lm" {
		if accel, e := planMLX(v, info, opts); e == nil && accel != nil {
			applyMLXEstimate(plan, M{"acceleration": accel})
		}
	}
	plan["draft_bytes"] = draftBytes
	if opts["missing_base"] == true {
		plan["missing_base"] = true
	}
	return plan
}

func (s *Service) pickerCapacity() M {
	var ram, available, vram int64
	if stats, e := mem.VirtualMemory(); e == nil {
		ram, available = int64(stats.Total), int64(stats.Available)
	}
	// Unified memory must only be counted once. Reuse device information
	// already collected during startup, without starting a compute process.
	if isAccelerator(s.training.device) {
		for _, card := range s.training.cards {
			if card["shared_memory"] == true {
				continue
			}
			vram += int64(max(positiveMetric(card["total_gb"]), positiveMetric(card["vram_total_gb"])) * (1 << 30))
		}
	}
	return M{"ram": ram, "available": available, "vram": vram, "total": ram + vram}
}
