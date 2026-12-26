// Package recipe compiles a data recipe into a row generator. It has no
// access to workspace files, model credentials or the desktop transport.
package recipe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/nikolalohinski/gonja/v2/config"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/loaders"
)

type Map = map[string]any

func get(m Map, k string) string { v, _ := m[k].(string); return v }
func object(x any) Map           { m, _ := x.(Map); return m }
func array(x any) []any          { v, _ := x.([]any); return v }
func number(m Map, k string, fallback float64) float64 {
	switch v := m[k].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case nil:
		return fallback
	}
	return math.NaN()
}

var environment = templateEnvironment()
var exactValue = regexp.MustCompile(`^\{\{\s*([\p{L}_][\p{L}\p{N}_]*)\s*\}\}$`)

type template struct {
	text     string
	compiled *exec.Template
	exact    string
}

func parseTemplate(text string, refs map[string]bool) (result template, err error) {
	result.text = text
	if !strings.Contains(text, "{{") && !strings.Contains(text, "{%") && !strings.Contains(text, "{#") {
		return result, nil
	}
	if len(text) > 256<<10 {
		return result, errors.New("模板过大")
	}
	defer func() {
		if recover() != nil {
			err = errors.New("模板语法无效")
		}
	}()
	cfg := config.New()
	cfg.StrictUndefined = true
	cfg.KeepTrailingNewline = true
	if m := exactValue.FindStringSubmatch(text); m != nil {
		result.exact = m[1]
	}
	loader := loaders.MustNewMemoryLoader(map[string]string{"/row": text})
	result.compiled, err = exec.NewTemplate("/row", cfg, loader, environment)
	if err != nil {
		return result, fmt.Errorf("模板语法错误：%w", err)
	}
	b := bindings{refs: refs, locals: map[string]bool{}}
	b.block(result.compiled.Root().Nodes)
	return result, b.err
}

type templateOutput struct {
	ctx        context.Context
	text       strings.Builder
	iterations int
}

func (b *templateOutput) Write(data []byte) (int, error) {
	if b.ctx.Err() != nil {
		return 0, b.ctx.Err()
	}
	if len(data)+b.text.Len() > templateLimit {
		return 0, errors.New("模板输出超过 4 MiB")
	}
	return b.text.Write(data)
}

func (t template) render(ctx context.Context, row Map) (string, error) {
	if t.compiled == nil {
		return t.text, nil
	}
	out := &templateOutput{ctx: ctx}
	vars := exec.EmptyContext().Update(exec.NewContext(row))
	vars.Set(budgetKey, out)
	if err := t.compiled.Execute(out, vars); err != nil {
		return "", fmt.Errorf("模板计算失败：%w", err)
	}
	return out.text.String(), nil
}

func convert(s, kind string) (any, error) {
	clean := strings.TrimSpace(s)
	switch kind {
	case "", "str", "string":
		return s, nil
	case "float", "float64":
		if f, err := strconv.ParseFloat(clean, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return f, nil
		}
	case "int", "int64":
		if n, err := strconv.ParseInt(clean, 10, 64); err == nil {
			return n, nil
		}
		if n, err := strconv.ParseFloat(clean, 64); err == nil && n >= math.MinInt64 && n < math.MaxInt64 {
			return int64(n), nil
		}
	case "bool":
		if b, err := strconv.ParseBool(clean); err == nil {
			return b, nil
		}
	case "json", "list", "dict":
		var v any
		if json.Unmarshal([]byte(clean), &v) == nil && (kind == "json" || kind == "list" && array(v) != nil || kind == "dict" && object(v) != nil) {
			return v, nil
		}
	}
	return nil, fmt.Errorf("无法将表达式结果转换为 %s", kind)
}

func transform(ctx context.Context, v any, row Map, templates map[string]template) (any, error) {
	switch val := v.(type) {
	case string:
		t := templates[val]
		// Structural mappings should retain numeric or nested values; a mixed
		// literal and expression is still a rendered string.
		if t.exact != "" {
			if x, ok := row[t.exact]; ok {
				return x, nil
			}
		}
		return t.render(ctx, row)
	case []any:
		out := make([]any, len(val))
		for i, x := range val {
			v, e := transform(ctx, x, row, templates)
			if e != nil {
				return nil, e
			}
			out[i] = v
		}
		return out, nil
	case Map:
		out := Map{}
		for k, x := range val {
			v, e := transform(ctx, x, row, templates)
			if e != nil {
				return nil, e
			}
			out[k] = v
		}
		return out, nil
	}
	return v, nil
}
