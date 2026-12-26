package recipe

import (
	"errors"
	"fmt"
	"maps"

	controls "github.com/nikolalohinski/gonja/v2/builtins/control_structures"
	"github.com/nikolalohinski/gonja/v2/nodes"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

// Bind references on the parsed tree. Local variables, attribute names,
// named arguments and literals must never create column dependencies.
type bindings struct {
	refs, locals map[string]bool
	err          error
	depth        int
}

func (b *bindings) block(body []nodes.Node) {
	for _, node := range body {
		if b.err != nil {
			return
		}
		switch n := node.(type) {
		case *nodes.Output:
			n.Expression = b.expr(n.Expression)
			n.Condition = b.expr(n.Condition)
			n.Alternative = b.expr(n.Alternative)
		case *nodes.ControlStructureBlock:
			switch ctl := n.ControlStructure.(type) {
			case *localAssignment:
				ctl.value = b.expr(ctl.value)
				b.locals[ctl.name.Val] = true
			case *controls.IfControlStructure:
				b.args(ctl.Conditions, nil)
				for _, branch := range ctl.Wrappers {
					b.block(branch.Nodes)
				}
			case *controls.ForControlStructure:
				if ctl.Recursive {
					b.err = errors.New("不支持递归模板循环")
					return
				}
				ctl.ObjectEvaluator = iterable{b.expr(ctl.ObjectEvaluator)}
				scope := b.locals
				b.locals = maps.Clone(scope)
				b.locals[ctl.Key], b.locals[ctl.Value], b.locals["loop"] = true, true, true
				ctl.IfCondition = b.expr(ctl.IfCondition)
				if ctl.BodyWrapper != nil {
					b.block(ctl.BodyWrapper.Nodes)
				}
				b.locals = scope
				if ctl.EmptyWrapper != nil {
					b.block(ctl.EmptyWrapper.Nodes)
				}
			}
		}
	}
}

func (b *bindings) args(args []nodes.Expression, options map[string]nodes.Expression) {
	for i, v := range args {
		args[i] = b.expr(v)
	}
	for k, v := range options {
		options[k] = b.expr(v)
	}
}

func (b *bindings) expr(expr nodes.Expression) nodes.Expression {
	if b.err != nil || expr == nil {
		return expr
	}
	if b.depth > 128 {
		b.err = templateTooLarge
		return expr
	}
	b.depth++
	defer func() { b.depth-- }()
	switch n := expr.(type) {
	case *nodes.Name:
		key := n.Name.Val
		if key == "self" {
			b.err = errors.New("不支持模板自引用")
		}
		if !b.locals[key] {
			b.refs[key] = true
		}
	case *nodes.BinaryExpression:
		n.Left, n.Right = b.expr(n.Left), b.expr(n.Right)
		switch n.Operator.Token.Type {
		case tokens.Addition, tokens.Tilde, tokens.Multiply:
			return boundedBinary{n}
		}
	case *nodes.UnaryExpression:
		n.Term = b.expr(n.Term)
	case *nodes.Negation:
		n.Term = b.expr(n.Term)
	case *nodes.ConditionalExpression:
		n.Condition, n.Expression, n.Alternative = b.expr(n.Condition), b.expr(n.Expression), b.expr(n.Alternative)
	case *nodes.GetSlice:
		n.Node, n.Start, n.End, n.Step = b.expr(n.Node), b.expr(n.Start), b.expr(n.End), b.expr(n.Step)
	case *nodes.GetAttribute:
		n.Node = b.expr(n.Node)
	case *nodes.GetItem:
		n.Node, n.Arg = b.expr(n.Node), b.expr(n.Arg)
	case *nodes.FilteredExpression:
		n.Expression = b.expr(n.Expression)
		for _, filter := range n.Filters {
			if !environment.Filters.Exists(filter.Name) {
				b.err = fmt.Errorf("不支持过滤器 %s", filter.Name)
				return expr
			}
			b.args(filter.Args, filter.Kwargs)
		}
	case *nodes.TestExpression:
		n.Expression = b.expr(n.Expression)
		b.args(n.Test.Args, n.Test.Kwargs)
	case *nodes.Call:
		fn, ok := n.Func.(*nodes.GetAttribute)
		if !ok || !methodAllowed(fn.Attribute) {
			b.err = fmt.Errorf("不支持调用 %s", n.Func)
			return expr
		}
		fn.Node = b.expr(fn.Node)
		n.Parent = fn.Node
		b.args(n.Args, n.Kwargs)
	case *nodes.List:
		b.args(n.Val, nil)
	case *nodes.Tuple:
		b.args(n.Val, nil)
	case *nodes.Dict:
		for _, p := range n.Pairs {
			b.expr(p)
		}
	case *nodes.Pair:
		n.Key, n.Value = b.expr(n.Key), b.expr(n.Value)
	}
	return expr
}
