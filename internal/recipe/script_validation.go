package recipe

import (
	"context"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
	sitter "github.com/tree-sitter/go-tree-sitter"
	js "github.com/tree-sitter/tree-sitter-javascript/bindings/go"
	ts "github.com/tree-sitter/tree-sitter-typescript/bindings/go"
)

// Only the parser is used. Transform never bundles, resolves imports, reads
// config files, or evaluates the generated program.
func (c *formatCheck) reviewSource(ctx context.Context, source string) []checkIssue {
	loader := api.LoaderJS
	grammar := js.Language()
	switch c.language {
	case "typescript", "ts":
		grammar = ts.LanguageTypescript()
		loader = api.LoaderTS
	case "jsx":
		loader = api.LoaderJSX
	case "tsx":
		grammar = ts.LanguageTSX()
		loader = api.LoaderTSX
	}
	options := api.TransformOptions{
		Loader:     loader,
		LogLevel:   api.LogLevelSilent,
		Target:     api.ESNext,
		JSX:        api.JSXPreserve,
		Sourcefile: "recipe-input",
	}
	parse := func(snippet bool) (string, api.TransformResult) {
		if snippet {
			// Quell false top-level return diagnostics without running a script.
			unit := "async function __recipe_snippet__(){\n" + source + "\n}"
			return unit, api.Transform(unit, options)
		}
		unit := source + "\n;export {};"
		return unit, api.Transform(unit, options)
	}
	snippet := c.shape == "snippet"
	unit, res := parse(snippet)
	if c.shape == "auto" && len(res.Errors) != 0 {
		if text, body := parse(true); len(body.Errors) == 0 {
			unit, res, snippet = text, body, true
		}
	}
	line := func(n int) int {
		if snippet {
			n--
		}
		return max(1, n)
	}
	issues := []checkIssue{}
	add := func(level string, msg api.Message) {
		if len(issues) >= 32 {
			return
		}
		code := msg.ID
		if code == "" {
			code = "syntax"
		}
		issue := checkIssue{level: level, code: code, reason: msg.Text}
		if loc := msg.Location; loc != nil {
			issue.line = line(loc.Line)
			issue.column = loc.Column + 1
		}
		issues = append(issues, issue)
	}
	for _, failure := range res.Errors {
		add("error", failure)
	}
	if len(res.Errors) > 0 || c.mode == "syntax" || ctx.Err() != nil {
		return issues
	}
	for _, w := range res.Warnings {
		add("warning", w)
	}
	parser := sitter.NewParser()
	defer parser.Close()
	if e := parser.SetLanguage(sitter.NewLanguage(grammar)); e != nil {
		return invalidFormat("parser", "静态检查器无法初始化")
	}
	code := []byte(unit)
	tree := parser.ParseCtx(ctx, code, nil)
	if tree == nil {
		return invalidFormat("parser", "代码解析已中止")
	}
	defer tree.Close()
	type scope struct {
		parent   *scope
		declared map[string]*sitter.Node
		used     map[string]bool
		local    bool
	}
	newScope := func(parent *scope, local bool) *scope {
		return &scope{parent: parent, declared: map[string]*sitter.Node{}, used: map[string]bool{}, local: local}
	}
	issue := func(n *sitter.Node, kind, reason, severity string) {
		if len(issues) >= 32 {
			return
		}
		pos := n.StartPosition()
		issues = append(issues, checkIssue{severity, kind, reason, line(int(pos.Row) + 1), int(pos.Column) + 1})
	}
	var walk func(*sitter.Node, *scope, int)
	walk = func(n *sitter.Node, current *scope, depth int) {
		if n == nil || len(issues) >= 32 || ctx.Err() != nil {
			return
		}
		if depth > 256 {
			issue(n, "complexity", "嵌套过深，跳过后续检查", "error")
			return
		}
		name := n.Kind()
		nested := false
		switch name {
		case "statement_block",
			"function_declaration",
			"arrow_function",
			"function_expression",
			"method_definition",
			"class_static_block",
			"for_statement",
			"for_in_statement",
			"catch_clause":
			current = newScope(current, true)
			nested = true
		case "variable_declarator":
			if key := n.ChildByFieldName("name"); key != nil && key.Kind() == "identifier" {
				exported := n.Parent() != nil && n.Parent().Parent() != nil &&
					n.Parent().Parent().Kind() == "export_statement"
				if !exported {
					current.declared[key.Utf8Text(code)] = key
				}
			}
		case "shorthand_property_identifier", "identifier":
			parent := n.Parent()
			if parent != nil && parent.Kind() == "variable_declarator" {
				if key := parent.ChildByFieldName("name"); key != nil && key.StartByte() == n.StartByte() {
					return
				}
			}
			current.used[n.Utf8Text(code)] = true
		case "debugger_statement":
			issue(n, "no-debugger", "遗留的 debugger 语句", "warning")
		case "new_expression":
			if ctor := n.ChildByFieldName("constructor"); ctor != nil && ctor.Utf8Text(code) == "Array" {
				issue(n, "no-new-array", "请检查 Array 构造参数与预期元素数量", "warning")
			}
		case "call_expression":
			if fn := n.ChildByFieldName("function"); fn != nil && fn.Kind() == "identifier" &&
				fn.Utf8Text(code) == "eval" {
				issue(n, "no-eval", "避免动态执行字符串", "warning")
			}
		case "assignment_expression":
			lhs, rhs := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if lhs != nil && rhs != nil && lhs.Kind() == "identifier" && lhs.Utf8Text(code) == rhs.Utf8Text(code) {
				issue(n, "no-self-assign", "变量被赋给自身", "error")
			}
		case "binary_expression":
			lhs, rhs := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if lhs != nil && rhs != nil && lhs.Kind() == "identifier" && lhs.Utf8Text(code) == rhs.Utf8Text(code) {
				op := strings.TrimSpace(string(code[lhs.EndByte():rhs.StartByte()]))
				if op == "===" || op == "==" || op == "!==" || op == "!=" {
					issue(n, "no-self-compare", "比较操作的两侧是同一个变量", "warning")
				}
			}
		}
		if name == "program" {
			nested = true
		}
		ended := false
		for i := uint(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if child == nil || child.Kind() == "comment" {
				continue
			}
			if ended && (name == "statement_block" || name == "program") && child.Kind() != "function_declaration" {
				issue(child, "no-unreachable", "此语句无法执行", "error")
				ended = false
			}
			walk(child, current, depth+1)
			switch child.Kind() {
			case "continue_statement", "break_statement", "throw_statement", "return_statement":
				ended = true
			}
		}
		if nested {
			for key, id := range current.declared {
				if !current.used[key] && !strings.HasPrefix(key, "_") {
					issue(id, "no-unused-vars", "未使用的变量 "+key, "warning")
				}
			}
			if current.local {
				for key := range current.used {
					if current.declared[key] == nil {
						current.parent.used[key] = true
					}
				}
			}
		}
	}
	walk(tree.RootNode(), newScope(nil, false), 0)
	return issues
}
