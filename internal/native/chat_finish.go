package native

import "strings"

// A length stop can mean an output budget or an exhausted context window.
// Tool usage is cumulative across passes and cannot establish a full window.
func responseStop(parts []M, finish string, quoteCut bool, stats chatStats, window int) string {
	visible, tool := false, false
	for _, part := range parts {
		switch part["type"] {
		case "text":
			visible = visible || strings.TrimSpace(str(part, "text")) != ""
		case "tool-call":
			tool = true
		case "audio", "image", "file":
			visible = true
		}
	}
	switch finish {
	case "context_window", "context_length_exceeded", "context_window_exceeded", "model_context_window_exceeded":
		return "context_window"
	case "length", "max_tokens", "max_output_tokens":
		if !tool && window > 0 && stats.input > 0 && stats.input+stats.tokens >= window {
			return "context_window"
		}
		return "length"
	case "content_filter":
		return "content_filter"
	}
	if !visible && !tool {
		return "empty"
	}
	if quoteCut && visible && !tool {
		return "quote_cut"
	}
	return ""
}
