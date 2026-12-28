package hostenv

import (
	"regexp"
	"strings"
)

var sensitive = regexp.MustCompile(
	"(?i)password|credential|secret|authorization|bearer |(access|refresh|api|hf)[_-]?(key|token)|[?&](token|key)=|sk-[a-zA-Z0-9_-]{12,}|hf_[a-zA-Z0-9]{12,}|bq[kda]?-[a-f0-9]{48}|gh[pousr]_[a-zA-Z0-9_]{20,}|github_pat_|xox[baprs]-|[?&](signature|x-amz-signature|auth|code)=|token[ =:]|[a-z0-9_-]*session_cookie|https?://[^/ ]+:[^/ ]+@|https?://127[.]0[.]0[.]1:[0-9]+/[a-z0-9_-]{40,}|cookie:|access[ _-]?key[ _-]?id",
)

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
