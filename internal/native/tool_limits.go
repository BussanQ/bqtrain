package native

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	defaultToolChars = 12288
	minToolChars     = 128
	maxToolChars     = 65536
	toolLimitKey     = "bq_tool_chars"
	toolLimitEnv     = "BQTRAIN_TOOL_RESULT_MAX_CHARS"
)

func (s *Service) toolCharLimit(external bool) (int, bool) {
	n, locked := 0, false
	if raw := strings.TrimSpace(os.Getenv(toolLimitEnv)); raw != "" {
		value, e := strconv.Atoi(raw)
		if e == nil && value >= minToolChars && value <= maxToolChars {
			n, locked = value, true
		}
	}
	if !locked {
		n = num(M{"n": s.get(toolLimitKey, defaultToolChars)}, "n")
		if n < minToolChars || n > maxToolChars {
			n = defaultToolChars
		}
	}
	if external {
		n = min(n, defaultToolChars)
	}
	return n, locked
}

func cutToolText(text string, limit int, suffix string) string {
	if len(text) <= limit || utf8.RuneCountInString(text) <= limit {
		return text
	}
	remaining := max(0, limit-utf8.RuneCountInString(suffix))
	for i := range text {
		if remaining == 0 {
			return text[:i] + suffix
		}
		remaining--
	}
	return text
}

// Code execution and its output files stay under the same per-thread root,
// lock, approval and rewind journal. Keep files within read_file's byte limit.
func codeOutput(dir *os.Root, out *gitBuffer, runErr error, budget int) (string, error) {
	text := strings.ToValidUTF8(out.String(), "")
	if runErr != nil {
		text += fmt.Sprintf("\n%v", runErr)
	}
	if !out.truncated && utf8.RuneCountInString(text) <= budget {
		return text, nil
	}
	if out.truncated || len(text) > scratchLimit {
		const truncated = "\n[输出已达到 4 MiB 存储上限]"
		end := min(len(text), scratchLimit-len(truncated))
		for end > 0 && end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end] + truncated
	}
	name := "tool-output-" + randomID() + ".txt"
	_, err := writeWorkspaceFile(dir, name, strings.NewReader(text), scratchLimit, "")
	if err != nil {
		return cutToolText(text, budget, "\n[输出已截断，未能保存文件]"), nil
	}
	suffix := "\n[较长输出已保存到 " + name + "，可分段读取]"
	return cutToolText(text, budget, suffix), nil
}
