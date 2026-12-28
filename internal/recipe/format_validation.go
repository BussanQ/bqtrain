package recipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

// Local checks are data, never paths or callbacks. Accept identifiers from
// imported Data Designer recipes, but only map the documented built-ins.
type formatCheck struct{ language, mode, shape string }

func compileCheck(cfg Map) (*formatCheck, error) {
	if cfg["batch_size"] != nil && !integer(cfg, "batch_size", 1, 10000) {
		return nil, errors.New("校验批大小须为 1 到 10000")
	}
	opts := object(cfg["validator_params"])
	check := &formatCheck{
		language: get(opts, "code_lang"),
		mode:     get(opts, "validation_mode"),
		shape:    get(opts, "code_shape"),
	}
	switch get(cfg, "validator_type") {
	case "code":
	case "json", "markdown":
		check.language = get(cfg, "validator_type")
	case "local_callable":
		marker := get(opts, "validation_function")
		if marker == "" {
			marker = get(cfg, "validation_function")
		}
		parts := strings.Split(marker, ":")
		switch parts[0] {
		case "unsloth_json_validator", "unsloth_markdown_validator":
			if len(parts) != 1 {
				return nil, errors.New("格式校验名称无效")
			}
			check.language = strings.Split(parts[0], "_")[1]
		case "unsloth_oxc_validator":
			if len(parts) > 4 || len(parts) == 1 {
				return nil, errors.New("请指定 JS 或 TS 校验语言")
			}
			check.language = parts[1]
			if len(parts) > 2 {
				check.mode = parts[2]
			}
			if len(parts) > 3 {
				check.shape = parts[3]
			}
		default:
			return nil, errors.New("仅可选择内置格式校验器")
		}
	default:
		return nil, errors.New("不支持此校验器")
	}
	if check.mode == "" {
		check.mode = get(opts, "mode")
	}
	if check.mode == "" {
		check.mode = "syntax"
	}
	if check.shape == "" {
		check.shape = "auto"
	}
	switch check.language {
	case "json",
		"markdown",
		"python",
		"sql",
		"sql:ansi",
		"sql:postgres",
		"sql:sqlite",
		"sql:mysql",
		"sql:tsql",
		"sql:bigquery":
	case "js", "javascript", "jsx", "ts", "typescript", "tsx":
		if !slices.Contains([]string{"auto", "module", "snippet"}, check.shape) ||
			!slices.Contains([]string{"syntax", "lint", "syntax+lint"}, check.mode) {
			return nil, errors.New("无效的代码检查模式或代码形式")
		}
	default:
		return nil, fmt.Errorf("不支持校验语言 %q", check.language)
	}
	return check, nil
}

type checkIssue struct {
	level, code, reason string
	line, column        int
}

func invalidFormat(code, reason string) []checkIssue {
	return []checkIssue{{level: "error", code: code, reason: reason}}
}

func (c *formatCheck) validate(ctx context.Context, cfg, row Map) Map {
	if c.language == "python" || strings.HasPrefix(c.language, "sql") {
		return validateCode(cfg, row)
	}
	results := Map{}
	var messages []string
	issues := []Map{}
	nerr, nwarn := 0, 0
	for _, t := range array(cfg["target_columns"]) {
		field := t.(string)
		valid := true
		for _, d := range c.review(ctx, row[field]) {
			if d.level == "warning" {
				nwarn++
			} else {
				valid = false
				nerr++
				if len(messages) < 6 {
					messages = append(messages, field+" · "+d.reason)
				}
			}
			if len(issues) < 40 {
				issues = append(
					issues,
					Map{
						"column":       field,
						"severity":     d.level,
						"code":         d.code,
						"message":      d.reason,
						"line":         d.line,
						"column_index": d.column,
					},
				)
			}
		}
		results[field] = valid
	}
	return Map{
		"is_valid":      nerr == 0,
		"error_count":   nerr,
		"warning_count": nwarn,
		"error_message": strings.Join(messages, "\n"),
		"columns":       results,
		"diagnostics":   issues,
	}
}

func (c *formatCheck) review(ctx context.Context, value any) []checkIssue {
	if value == nil {
		return invalidFormat("empty", "缺少输入")
	}
	s, ok := value.(string)
	if !ok && c.language == "json" {
		wire, err := json.Marshal(value)
		if err != nil || len(wire) > 1<<20 {
			return invalidFormat("json", "无法转换成有效的 JSON")
		}
		return nil
	}
	if !ok || strings.TrimSpace(s) == "" {
		return invalidFormat("empty", "需要非空文本")
	}
	if !utf8.ValidString(s) || len(s) > 1<<20 || strings.ContainsRune(s, 0) {
		return invalidFormat("input", "文本无效或超过 1 MiB")
	}
	switch c.language {
	case "json":
		if !json.Valid([]byte(s)) {
			var raw json.RawMessage
			err := json.Unmarshal([]byte(s), &raw)
			if parse, ok := err.(*json.SyntaxError); ok {
				offset := min(len(s), max(int(parse.Offset)-1, 0))
				before := s[:offset]
				line, col := 1+strings.Count(
					before,
					"\n",
				), 1+utf8.RuneCountInString(
					before[strings.LastIndex(before, "\n")+1:],
				)
				return []checkIssue{{"error", "json", fmt.Sprintf("JSON 格式错误，第 %d 行第 %d 列", line, col), line, col}}
			}
			return invalidFormat("json", "需要一份完整的 JSON 值")
		}
	case "markdown":
		if line := openMarkdownFence(s); line > 0 {
			return []checkIssue{{"error", "fence", fmt.Sprintf("第 %d 行的代码围栏未闭合", line), line, 1}}
		}
		parser := goldmark.New(goldmark.WithExtensions(extension.GFM)).Parser()
		if !parser.Parse(text.NewReader([]byte(s))).HasChildren() {
			return invalidFormat("markdown", "未找到 Markdown 内容")
		}
	default:
		return c.reviewSource(ctx, s)
	}
	return nil
}

func openMarkdownFence(input string) int {
	var mark byte
	line, width := 0, 0
	for i, raw := range strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimLeft(raw, " ")
		if len(raw)-len(trimmed) > 3 {
			continue
		}
		for strings.HasPrefix(trimmed, ">") {
			trimmed = strings.TrimLeft(trimmed[1:], " ")
		}
		if len(trimmed) < 3 || (trimmed[0] != '`' && trimmed[0] != '~') {
			continue
		}
		n := 1
		for n < len(trimmed) && trimmed[n] == trimmed[0] {
			n++
		}
		if n < 3 {
			continue
		}
		switch {
		case mark == 0:
			if trimmed[0] == '`' && strings.ContainsRune(trimmed[n:], '`') {
				continue
			}
			line, width, mark = i+1, n, trimmed[0]
		case mark == trimmed[0] && n >= width && strings.TrimSpace(trimmed[n:]) == "":
			mark, line, width = 0, 0, 0
		}
	}
	return line
}
