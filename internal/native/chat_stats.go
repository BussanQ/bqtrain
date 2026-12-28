package native

import "math"

// One pass reports cumulative snapshots, often split across finish and usage
// chunks. Preserve the engine rate: GGUF counts N-1 steps, MLX counts N.
type chatStats struct {
	tokens, input, cached int
	drafted, accepted     int
	promptMS, promptRate  float64
	ms, rate              float64
	estimated, partial    bool
}

func positiveMetric(v any) float64 {
	n, ok := v.(float64)
	if !ok {
		switch x := v.(type) {
		case int:
			n = float64(x)
		case int64:
			n = float64(x)
		}
	}
	if n > 0 && !math.IsInf(n, 0) {
		return n
	}
	return 0
}

func tokenCount(m M, key string) int {
	n := num(m, key)
	if x, ok := m[key].(float64); ok && x != float64(n) {
		return 0
	}
	if n > 0 && int64(n) <= 1<<53-1 {
		return n
	}
	return 0
}

func (s *chatStats) observe(chunk M, engine string) {
	u, t := obj(chunk["usage"]), obj(chunk["timings"])
	if chunk["type"] == "bq_tool_usage" {
		// A complete snapshot replaces all earlier rounds, even if a later
		// round lacks timing coverage.
		*s = chatStats{partial: chunk["partial"] == true}
	}
	ev := obj(chunk["_toolEvent"])
	if len(ev) == 0 {
		ev = chunk
	}
	if ev["type"] == "context_usage" && ev["display_only"] != true {
		if s.input == 0 {
			s.input = tokenCount(ev, "prompt_tokens")
		}
		if s.tokens == 0 {
			s.tokens = tokenCount(ev, "completion_tokens")
		}
	}
	if cached := max(cachedCount(u), tokenCount(t, "cache_n")); cached > 0 {
		s.cached = cached
	}
	if n := tokenCount(u, "prompt_tokens"); n > 0 {
		s.input = n
	} else if s.input == 0 {
		s.input = tokenCount(t, "prompt_n")
		if engine != "splash" {
			s.input += tokenCount(t, "cache_n")
		}
	}
	if ms := positiveMetric(t["prompt_ms"]); ms > 0 {
		s.promptMS = ms
	}
	if rate := positiveMetric(t["prompt_per_second"]); rate > 0 {
		s.promptRate = rate
	} else if n := tokenCount(t, "prompt_n"); n > 0 && s.promptMS > 0 {
		s.promptRate = positiveMetric(float64(n) * 1000 / s.promptMS)
	}
	if draft := tokenCount(t, "draft_n"); draft > 0 {
		ok := tokenCount(t, "draft_n_accepted")
		if ok > 0 && ok <= draft || t["draft_n_accepted"] == float64(0) || t["draft_n_accepted"] == 0 {
			s.drafted, s.accepted = draft, ok
		}
	}
	n, predicted := tokenCount(u, "completion_tokens"), tokenCount(t, "predicted_n")
	// Legacy external tool loops can pair cumulative usage with only the
	// last pass's timings. Never present that rate as covering every token.
	if n > 0 && (predicted > 0 || chunk["id"] == "chatcmpl-external-tools") && predicted != n {
		s.tokens, s.rate, s.ms, s.estimated = n, 0, 0, false
		return
	}
	if n == 0 {
		n = predicted
	}
	if n > 0 && n != s.tokens {
		if s.tokens > 0 {
			s.rate, s.ms, s.estimated = 0, 0, false
		}
		s.tokens = n
	}
	if len(t) == 0 {
		return
	}
	ms := positiveMetric(t["predicted_ms"])
	if t["predicted_ms"] != nil && ms == 0 {
		return
	}
	rate := positiveMetric(t["predicted_per_second"])
	if per := positiveMetric(t["predicted_per_token_ms"]); rate == 0 && per > 0 {
		rate = positiveMetric(1000 / per)
	}
	if ms > 0 {
		s.ms = ms
	}
	if rate > 0 {
		s.rate, s.estimated = rate, t["source"] == "studio" || t["estimated"] == true
	} else if s.rate == 0 && ms > 0 && predicted > 1 && t["source"] == nil && chunk["type"] != "bq_tool_usage" {
		// Only approximate a known engine's own window. Never infer decode
		// time from the tail of the HTTP stream or a tool loop.
		switch engine {
		case "llama.cpp":
			s.rate = positiveMetric(float64(predicted-1) * 1000 / ms)
		case "mlx-lm":
			s.rate = positiveMetric(float64(predicted) * 1000 / ms)
		}
		s.estimated = s.rate > 0
	}
}

func (s chatStats) save(bq M) {
	if s.promptMS > 0 {
		bq["promptMs"] = s.promptMS
	}
	if s.promptRate > 0 {
		bq["promptTps"] = s.promptRate
	}
	if s.drafted > 0 {
		bq["drafted"], bq["accepted"] = s.drafted, s.accepted
	}
	if s.input > 0 {
		bq["input"] = s.input
		if s.cached > 0 {
			bq["cached"] = min(s.cached, s.input)
		}
	}
	if s.tokens > 0 {
		bq["tokens"] = s.tokens
	}
	if s.ms > 0 {
		bq["decodeMs"] = s.ms
	}
	if s.rate > 0 {
		bq["decodeTps"] = s.rate
	}
	if s.estimated {
		bq["estimated"] = true
	}
	if s.partial {
		bq["partial"] = true
	}
}

// Sum each completed pass exactly once. Weight engine rates by decode time
// only. A pass without a window cannot be combined with a timed pass.
func (s chatStats) plus(next chatStats) chatStats {
	out := chatStats{
		tokens: s.tokens + next.tokens, input: next.input, cached: next.cached,
		partial:   s.partial || s.tokens == 0 || next.tokens == 0,
		estimated: s.estimated || next.estimated,
	}
	if out.input == 0 {
		out.input = s.input
		out.cached = s.cached
	}
	if s.drafted > 0 && next.drafted > 0 && !out.partial {
		out.drafted = s.drafted + next.drafted
		out.accepted = s.accepted + next.accepted
	}
	if s.promptMS > 0 && next.promptMS > 0 && s.promptRate > 0 && next.promptRate > 0 && !out.partial {
		out.promptMS = positiveMetric(s.promptMS + next.promptMS)
		if out.promptMS > 0 {
			out.promptRate = positiveMetric((s.promptRate*s.promptMS + next.promptRate*next.promptMS) / out.promptMS)
		}
	}
	if s.ms > 0 && next.ms > 0 && s.rate > 0 && next.rate > 0 && !out.partial {
		out.ms = positiveMetric(s.ms + next.ms)
		if out.ms > 0 {
			out.rate = positiveMetric((s.rate*s.ms + next.rate*next.ms) / out.ms)
		}
	}
	return out
}

func (s chatStats) toolChunk(finish string) M {
	u, t := M{}, M{}
	if s.promptMS > 0 {
		t["prompt_ms"] = s.promptMS
	}
	if s.promptRate > 0 {
		t["prompt_per_second"] = s.promptRate
	}
	if s.drafted > 0 {
		t["draft_n"], t["draft_n_accepted"] = s.drafted, s.accepted
	}
	if s.tokens > 0 {
		u["completion_tokens"], t["predicted_n"] = s.tokens, s.tokens
	}
	if s.input > 0 {
		u["prompt_tokens"] = s.input
		if s.cached > 0 {
			u["prompt_tokens_details"] = M{"cached_tokens": min(s.input, s.cached)}
		}
		u["total_tokens"] = s.input + s.tokens
	}
	if s.ms > 0 {
		t["predicted_ms"] = s.ms
	}
	if s.rate > 0 {
		t["predicted_per_second"] = s.rate
	}
	if s.estimated {
		t["estimated"] = true
	}
	chunk := M{"type": "bq_tool_usage", "usage": u, "timings": t, "partial": s.partial || finish == "", "choices": []M{}}
	if finish != "" {
		chunk["choices"] = []M{{"delta": M{}, "finish_reason": finish}}
	}
	return chunk
}
