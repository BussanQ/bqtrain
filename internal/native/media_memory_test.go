package native

import (
	"net/http/httptest"
	"testing"
)

func TestMediaMemoryThresholds(t *testing.T) {
	gib := int64(1 << 30)
	if m := mediaMemoryBudget(9*gib, 8*gib, 0, "auto", .9); m["exceeds"] != true || m["available_bytes"] != 7*gib {
		t.Fatal(m)
	}
	if m := mediaMemoryBudget(7*gib, 32*gib, 8*gib, "fast", .8); m["exceeds"] != true {
		t.Fatal(m)
	}
	if m := mediaMemoryBudget(9*gib, 16*gib, 8*gib, "low_vram", .8); m["exceeds"] != false {
		t.Fatal(m)
	}
	s := testService(t)
	r := httptest.NewRequest("POST", "/", nil)
	const more = 1 << 59
	confirm := M{"accept_memory_risk": true}
	if s.checkMediaMemory(r, more, confirm) == nil {
		t.Fatal("no preference")
	}
	agentAPI(t, s, "PUT", "settings/model-memory", M{"allow_oversized_load": true}, 200)
	if s.checkMediaMemory(r, more, nil) == nil || s.checkMediaMemory(r, more, confirm) != nil {
		t.Fatal("wrong confirmation behavior")
	}
	if s.checkMediaMemory(WithClientLocation(r, false, true), more, confirm) == nil {
		t.Fatal("remote bypass")
	}
}

func TestMediaGridDevices(t *testing.T) {
	s := testService(t)
	s.training.device = "cuda"
	s.training.gpuSelectors = []string{"GPU-aa", "GPU-bb"}
	s.training.cards = []M{{"free_gb": 2.0, "total_gb": 16.0}, {"free_gb": 8.0, "total_gb": 16.0}}
	a, b := float64(0), float64(1)
	req := M{"gpu_ids": []any{b, a}}
	if mask, e := s.training.renderDevices(req); e != nil || mask != "GPU-bb,GPU-aa" {
		t.Fatal(mask, e)
	}
	for _, bad := range []M{{"gpu_ids": []any{a, a}}, {"gpu_ids": []any{1.1}}, {"gpu_ids": []any{b, a}, "memory_mode": "low_vram"}, {"transformer_cache_threshold": 1.2}, {"attention_backend": "bad"}} {
		if _, e := s.visualOptions(renderFamily("wan"), bad); e == nil {
			t.Fatal(bad)
		}
	}
	gib := int64(1 << 30)
	for _, row := range []struct {
		ids  []any
		want int64
	}{{[]any{b}, 7*gib + gib/2}, {[]any{a, b}, 9 * gib}, {nil, gib + gib/2}} {
		got := cardBudget(s.training.cards, row.ids, 8*gib, 16*gib, "fast", 1)
		if got["available_bytes"] != row.want {
			t.Fatal(got, row)
		}
	}
}
