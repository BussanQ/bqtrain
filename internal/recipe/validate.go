package recipe

import (
	"errors"
	"math"
	"math/rand/v2"
	"slices"
	"strings"

	sqlparser "github.com/rqlite/sql"
	sitter "github.com/tree-sitter/go-tree-sitter"
	python "github.com/tree-sitter/tree-sitter-python/bindings/go"
)

func integer(v Map, k string, low, high int) bool {
	n := number(v, k, math.NaN())
	return n >= float64(low) && n <= float64(high) && n == math.Trunc(n)
}
func validateSeed(seed Map) error {
	if seed == nil {
		return nil
	}
	if !slices.Contains([]string{"", "ordered", "shuffle"}, get(seed, "sampling_strategy")) {
		return errors.New("种子采样方式无效")
	}
	sel := object(seed["selection_strategy"])
	if len(sel) > 0 {
		if sel["start"] != nil {
			if !integer(sel, "start", 0, math.MaxInt32) || !integer(sel, "end", int(number(sel, "start", 0)), math.MaxInt32) {
				return errors.New("种子起止行范围无效")
			}
		} else if !integer(sel, "num_partitions", 1, math.MaxInt32) || !integer(sel, "index", 0, int(number(sel, "num_partitions", 0))-1) {
			return errors.New("种子分区配置无效")
		}
	}
	source := object(seed["source"])
	switch get(source, "seed_type") {
	case "hf", "local":
		if strings.TrimSpace(get(source, "path")) == "" {
			return errors.New("请选择种子数据")
		}
	case "github_repo":
		if len(array(source["repos"])) == 0 || len(array(source["item_types"])) == 0 {
			return errors.New("请填写 GitHub 仓库并选择内容类型")
		}
		for _, v := range array(source["item_types"]) {
			if v != "issues" && v != "pulls" && v != "commits" {
				return errors.New("GitHub 内容类型无效")
			}
		}
		if source["limit"] != nil && !integer(source, "limit", 1, 5000) || source["max_comments_per_item"] != nil && !integer(source, "max_comments_per_item", 0, 200) {
			return errors.New("GitHub 条目或评论数量无效")
		}
	case "unstructured":
		if len(array(source["paths"])) == 0 && get(source, "path") == "" {
			return errors.New("请添加待分块文档")
		}
		if source["chunk_size"] != nil && !integer(source, "chunk_size", 1, 20000) || source["chunk_overlap"] != nil && !integer(source, "chunk_overlap", 0, int(number(source, "chunk_size", 1200))-1) {
			return errors.New("分块及重叠长度无效")
		}
	default:
		return errors.New("暂不支持此种子类型")
	}
	return nil
}

// Select before shuffling. Ranges are inclusive, and the last partition owns
// the remainder. The input is freshly decoded and belongs to this execution.
func (p *Plan) Select(rows []Map) ([]Map, error) {
	if p.Seed == nil {
		return []Map{nil}, nil
	}
	sel := object(p.Seed["selection_strategy"])
	n := len(rows)
	if sel["start"] != nil {
		start, end := int(number(sel, "start", 0)), int(number(sel, "end", 0))
		rows = rows[min(start, n):min(end+1, n)]
	} else if sel["index"] != nil {
		idx, count := int(number(sel, "index", 0)), int(number(sel, "num_partitions", 1))
		size := n / count
		end := (idx + 1) * size
		if idx == count-1 {
			end = n
		}
		rows = rows[idx*size : end]
	}
	if len(rows) == 0 {
		return nil, errors.New("所选种子范围没有数据")
	}
	if p.Seed["sampling_strategy"] == "shuffle" {
		rand.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
	}
	return rows, nil
}

// Parse generated text only. Neither code nor SQL is ever executed.
func validateCode(cfg, row Map) Map {
	lang := get(object(cfg["validator_params"]), "code_lang")
	results := Map{}
	all := true
	for _, target := range array(cfg["target_columns"]) {
		name := target.(string)
		text := strings.TrimSpace(get(row, name))
		ok := text != "" && len(text) <= 1<<20
		if ok && lang == "python" {
			parser := sitter.NewParser()
			if err := parser.SetLanguage(sitter.NewLanguage(python.Language())); err != nil {
				ok = false
			} else {
				tree := parser.Parse([]byte(text), nil)
				ok = tree != nil && !tree.RootNode().HasError()
				if tree != nil {
					tree.Close()
				}
			}
			parser.Close()
		} else if ok {
			statements, err := sqlparser.NewParser(strings.NewReader(text)).ParseStatements()
			ok = err == nil && len(statements) > 0
		}
		results[name] = ok
		all = all && ok
	}
	return Map{"is_valid": all, "columns": results}
}
