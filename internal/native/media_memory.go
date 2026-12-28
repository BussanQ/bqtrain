package native

import (
	"context"
	"errors"
	"net/http"

	"github.com/shirou/gopsutil/v4/mem"
)

// File size is a lower bound, not a prediction of activation memory.
// The same conservative test is used for the plan and final local files.
func mediaMemoryBudget(weights, available, vram int64, mode string, fraction float64) M {
	if weights <= 0 {
		return nil
	}
	source := "系统内存"
	budget := max(int64(0), available-(1<<30))
	if vram > 0 {
		usable := max(int64(0), int64(float64(vram)*fraction)-(512<<20))
		if mode == "low_vram" || mode == "balanced" {
			budget += usable
			source = "系统内存与显存（启用卸载）"
		} else {
			budget = usable
			source = "单卡显存"
		}
	}
	if available == 0 && vram == 0 {
		return nil
	}
	return M{"source": source, "estimated_bytes": weights, "available_bytes": budget, "exceeds": weights > budget}
}
func cardBudget(cards []M, ids []any, weights, ram int64, mode string, fraction float64) M {
	if len(cards) == 0 {
		return mediaMemoryBudget(weights, ram, 0, mode, fraction)
	}
	if len(ids) == 0 {
		ids = []any{float64(0)}
	}
	total := int64(0)
	measured := false
	for _, v := range ids {
		n, ok := v.(float64)
		if !ok || n < 0 || n >= float64(len(cards)) {
			continue
		}
		card := cards[int(n)]
		free := int64(positiveMetric(card["free_gb"]) * (1 << 30))
		if free > 0 || positiveMetric(card["total_gb"]) > 0 {
			measured = true
			total += max(int64(0), int64(float64(free)*fraction)-(512<<20))
		}
	}
	if !measured {
		return mediaMemoryBudget(weights, ram, 0, mode, fraction)
	}
	source := "所选显卡"
	if mode == "low_vram" || mode == "balanced" {
		source = "系统内存与所选显卡（启用卸载）"
		total += max(int64(0), ram-(1<<30))
	}
	return M{"source": source, "estimated_bytes": weights, "available_bytes": total, "exceeds": weights > total}
}

func (s *Service) mediaMemory(ctx context.Context, weights int64, options M) M {
	if weights <= 0 {
		return nil
	}
	var available int64
	if stats, e := mem.VirtualMemory(); e == nil {
		available = int64(stats.Available)
	}
	var cards []M
	if isAccelerator(s.training.device) {
		cards = s.training.liveCards(ctx)
	}
	return cardBudget(
		cards,
		list(options["gpu_ids"]),
		weights,
		available,
		str(options, "memory_mode"),
		positiveMetric(s.get("vram_budget_fraction", .9)),
	)
}
func (s *Service) mediaMemoryAllowed(r *http.Request) bool {
	return s.member == nil && s.owner() && !location(r.Context()).Remote &&
		s.get("model_memory_allow_oversized_load", false) == true
}
func (s *Service) checkMediaMemory(r *http.Request, weights int64, options M) error {
	if info := s.mediaMemory(r.Context(), weights, options); info["exceeds"] == true {
		if !s.mediaMemoryAllowed(r) || options["accept_memory_risk"] != true {
			return errors.New("权重大小超过当前可用预算，请卸载其他模型或启用低显存模式。需要强制加载时，请在本机推理引擎中开启允许超量加载并确认")
		}
	}
	return nil
}
func (s *Service) mediaPlan(r *http.Request, kind string, m M) (M, error) {
	plan, e := s.visualPlan(r, kind, m)
	if e != nil || kind == "audio" {
		return plan, e
	}
	if fit := s.mediaMemory(r.Context(), int64(num(plan, "required_bytes")), m); fit != nil {
		fit["can_override"] = s.mediaMemoryAllowed(r)
		plan["memory"] = fit
	}
	return plan, nil
}
