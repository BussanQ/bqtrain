package native

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"unicode"
)

const catalogSearch = "find_mcp_tools"

type toolCatalog struct {
	active   map[string]toolSpec
	deferred map[string]toolSpec
	budget   int
}

func (t toolSpec) connector() bool { return strings.HasPrefix(t.source, "bqm-") }
func toolDefinition(t toolSpec) M {
	return M{"type": "function", "function": M{"name": t.name, "description": t.description, "parameters": t.schema}}
}
func (c *toolCatalog) definitions() []M {
	names := slices.Sorted(maps.Keys(c.active))
	result := make([]M, 0, len(names))
	for _, name := range names {
		result = append(result, toolDefinition(c.active[name]))
	}
	return result
}
func newToolCatalog(all map[string]toolSpec, mode string, window int, background bool) (*toolCatalog, error) {
	c := &toolCatalog{active: all, budget: 4096}
	if window > 0 {
		c.budget = min(8192, max(512, window/4))
	}
	if background || mode == "all" {
		if len(all) > 64 {
			return nil, errors.New("工具过多，请使用按需加载或减少连接器")
		}
		return c, nil
	}
	available := map[string]toolSpec{}
	cost := 0
	for name, spec := range all {
		if !spec.connector() {
			continue
		}
		available[name] = spec
		if cost < c.budget {
			cost += roughTokens(encode(toolDefinition(spec)))
		}
	}
	if len(available) == 0 ||
		mode != "defer" && len(all) <= 64 && len(available) <= 12 && (cost < c.budget || len(available) <= 1) {
		return c, nil
	}
	c.active = maps.Clone(all)
	c.deferred = available
	for name := range available {
		delete(c.active, name)
	}
	c.active[catalogSearch] = toolSpec{source: "discovery", name: catalogSearch, display: "查找 MCP 工具", allow: true,
		description: "Find tools from the selected connectors by name, description or keyword. Use an empty query to list. Only the returned group becomes available on the next request. Searching does not invoke a connector. Use offset to see further matches.",
		schema: toolParameters(
			M{"query": toolString(256), "offset": M{"type": "integer", "minimum": float64(0), "maximum": float64(2048)}},
			"query",
		)}
	return c, nil
}

// The index contains only the already filtered tools in the user's grant.
// Each search replaces the active subset, without changing any permissions
// or announcing the whole connector catalog to an external model.
func (c *toolCatalog) search(args M, limit int) (string, error) {
	type hit struct {
		name  string
		score int
	}
	var hits []hit
	query := strings.ToLower(strings.TrimSpace(str(args, "query")))
	words := strings.FieldsFunc(query, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	for name, t := range c.deferred {
		heading := strings.ToLower(t.display + " " + name)
		description := strings.ToLower(t.description)
		score := 0
		if query != "" && strings.Contains(heading, query) {
			score += 6
		}
		for _, word := range words {
			if strings.Contains(heading, word) {
				score += 3
			} else if strings.Contains(description, word) {
				score++
			}
		}
		if len(words) == 0 || score > 0 {
			hits = append(hits, hit{name, score})
		}
	}
	slices.SortFunc(hits, func(a, b hit) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.name, b.name)
	})
	offset := min(len(hits), max(0, num(args, "offset")))
	selected := []M{}
	result := M{"matches": len(hits), "tools": selected}
	next := maps.Clone(c.active)
	for name := range c.deferred {
		delete(next, name)
	}
	left := c.budget
	for i := offset; i < len(hits); i++ {
		t := c.deferred[hits[i].name]
		tokens := roughTokens(encode(toolDefinition(t)))
		if len(selected) > 0 && (tokens > left || len(selected) >= 6 || len(next) >= 64) {
			break
		}
		candidate := M{"name": t.name, "label": excerpt(t.display, 100)}
		result["tools"] = append(selected, candidate)
		if len(encode(result))+32 > limit {
			if len(selected) == 0 {
				delete(candidate, "label")
				if len(encode(result))+16 > limit {
					return "", errors.New("工具结果限制过小，无法列出 MCP 工具")
				}
			} else {
				break
			}
		}
		selected = append(selected, candidate)
		next[t.name] = t
		left -= tokens
	}
	result["tools"] = selected
	if n := offset + len(selected); n < len(hits) {
		result["next_offset"] = n
	}
	c.active = next
	return encode(result), nil
}
func (c *toolCatalog) pending() []M {
	out := []M{}
	for _, name := range slices.Sorted(maps.Keys(c.deferred)) {
		if _, ok := c.active[name]; ok {
			continue
		}
		t := c.deferred[name]
		out = append(out, M{"name": t.display, "connector": t.source, "tokens": roughTokens(encode(toolDefinition(t)))})
	}
	return out
}
