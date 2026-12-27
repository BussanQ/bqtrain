package hostenv

import (
	"regexp"
	"strings"
)

var sensitive = regexp.MustCompile("(?i)password|credential|secret|authorization|bearer |(access|refresh|api|hf)[_-]?(key|token)|[?&](token|key)=|sk-[a-zA-Z0-9_-]{12,}|hf_[a-zA-Z0-9]{12,}")

func SafeLine(line string) string {
	if sensitive.MatchString(line) {
		return "[已隐藏凭据相关日志]"
	}
	line = strings.TrimSpace(line)
	if len(line) > 2048 {
		line = line[:2048] + "…"
	}
	return strings.ToValidUTF8(line, "")
}
