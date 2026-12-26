package recipe

import (
	"errors"
	"strings"

	"github.com/nikolalohinski/gonja/v2/builtins"
	"github.com/nikolalohinski/gonja/v2/exec"
	"github.com/nikolalohinski/gonja/v2/nodes"
	"github.com/nikolalohinski/gonja/v2/parser"
	"github.com/nikolalohinski/gonja/v2/tokens"
)

const (
	templateLimit = 4 << 20
	maxItems      = 65536
	budgetKey     = "\x00recipe.render"
)

var templateTooLarge = errors.New("模板计算超出大小或迭代次数限制")

func selectMethods[T any](methods *exec.MethodSet[T], allowed string) *exec.MethodSet[T] {
	out := map[string]exec.Method[T]{}
	for _, name := range strings.Fields(allowed) {
		if f, ok := methods.Get(name); ok {
			out[name] = f
		}
	}
	return exec.NewMethodSet(out)
}

func templateEnvironment() *exec.Environment {
	// Rows can share nested seed values across workers. Only expose read-only
	// methods, even if an expression calls a method on a nested object.
	methods := builtins.Methods
	methods.List = selectMethods(methods.List, "copy count index")
	methods.Dict = selectMethods(methods.Dict, "copy get keys items values")
	methods.Str = selectMethods(methods.Str, "strip lstrip rstrip split rsplit splitlines lower upper title capitalize casefold swapcase startswith endswith removeprefix removesuffix find rfind count partition rpartition isalpha isalnum islower isupper isdecimal isdigit isnumeric isascii isspace")
	filters := map[string]exec.FilterFunction{}
	const allowed = "abs attr capitalize default d dictsort e escape filesizeformat first float forceescape groupby int items join last length count list lower map max min pprint random rejectattr reject replace reverse round safe selectattr select sort string striptags sum title tojson trim truncate unique upper urlencode wordcount"
	for _, name := range strings.Fields(allowed) {
		if f, ok := builtins.Filters.Get(name); ok {
			filters[name] = limitedFilter(name, f)
		}
	}
	controls := exec.NewControlStructureSet(map[string]parser.ControlStructureParser{"set": parseLocal})
	for _, name := range []string{"if", "for", "raw", "break", "continue"} {
		if f, ok := builtins.ControlStructures.Get(name); ok {
			_ = controls.Register(name, f)
		}
	}
	return &exec.Environment{Context: exec.EmptyContext(), Filters: exec.NewFilterSet(filters), Tests: builtins.Tests, Methods: methods, ControlStructures: controls}
}

func limitedFilter(name string, f exec.FilterFunction) exec.FilterFunction {
	return func(e *exec.Evaluator, input *exec.Value, args *exec.VarArgs) *exec.Value {
		arg := func(idx int, key string) *exec.Value {
			if idx < len(args.Args) {
				return args.Args[idx]
			}
			return args.KwArgs[key]
		}
		switch name {
		case "join":
			if sep := arg(0, "d"); sep != nil && input.IsIterable() && len(sep.String()) > templateLimit/max(1, input.Len()-1) {
				return exec.AsValue(templateTooLarge)
			}
		case "tojson":
			if n := arg(0, "indent"); n != nil && (n.Integer() < 0 || n.Integer() > 16) {
				return exec.AsValue(templateTooLarge)
			}
		case "replace":
			if old, next := arg(0, "old"), arg(1, "new"); old != nil && next != nil {
				s, from, to := input.String(), old.String(), next.String()
				if growth := len(to) - len(from); growth > 0 {
					n := strings.Count(s, from)
					if limit := arg(2, "count"); limit != nil && limit.Integer() >= 0 {
						n = min(n, limit.Integer())
					}
					if n > (templateLimit-len(s))/growth {
						return exec.AsValue(templateTooLarge)
					}
				}
			}
		case "map", "list", "selectattr", "select", "reject", "rejectattr", "unique", "sort", "groupby", "reverse":
			if input.IsIterable() && input.Len() > maxItems {
				return exec.AsValue(templateTooLarge)
			}
		}
		v := f(e, input, args)
		if v.IsString() && len(v.String()) > templateLimit {
			return exec.AsValue(templateTooLarge)
		}
		return v
	}
}

// The built-in set statement also supports writing to attributes and array
// elements. Recipe assignments may only create a local variable.
type localAssignment struct {
	name  *tokens.Token
	value nodes.Expression
}

func (a *localAssignment) Position() *tokens.Token { return a.name }
func (a *localAssignment) String() string          { return "set " + a.name.Val }
func (a *localAssignment) Execute(r *exec.Renderer, _ *nodes.ControlStructureBlock) error {
	v := r.Eval(a.value)
	if v.IsError() {
		return v
	}
	if v.IsStrictUndefined() {
		return errors.New("赋值引用了未定义的变量")
	}
	r.Environment.Context.Set(a.name.Val, v.Interface())
	return nil
}

func parseLocal(_ *parser.Parser, args *parser.Parser) (nodes.ControlStructure, error) {
	name := args.Match(tokens.Name)
	if name == nil || name.Val == "loop" || name.Val == "self" || args.Match(tokens.Assign) == nil {
		return nil, errors.New("set 仅支持本地变量赋值")
	}
	v, err := args.ParseExpression()
	if err != nil {
		return nil, err
	}
	cond, alt, err := args.ParseCondition()
	if err != nil {
		return nil, err
	}
	if !args.End() || cond != nil && alt == nil {
		return nil, errors.New("赋值表达式无效")
	}
	if cond != nil {
		v = &nodes.ConditionalExpression{Expression: v, Condition: cond, Alternative: alt}
	}
	return &localAssignment{name, v}, nil
}

// Bound iteration even for nested loops that never render output.
type iterable struct{ nodes.Expression }

func (it iterable) Evaluate(e *exec.Evaluator) *exec.Value {
	v := e.Eval(it.Expression)
	if v.IsError() || !v.IsIterable() {
		return v
	}
	raw, _ := e.Environment.Context.Get(budgetKey)
	out, ok := raw.(*templateOutput)
	if !ok || v.Len() > maxItems-out.iterations {
		return exec.AsValue(templateTooLarge)
	}
	if err := out.ctx.Err(); err != nil {
		return exec.AsValue(err)
	}
	out.iterations += v.Len()
	return v
}

type operand struct {
	nodes.Expression
	v *exec.Value
}

func (o operand) Evaluate(*exec.Evaluator) *exec.Value { return o.v }

// Check expansion before gonja allocates an intermediate string or list.
// Delegate ordinary numerical operations to the original evaluator.
type boundedBinary struct{ *nodes.BinaryExpression }

func (b boundedBinary) Evaluate(e *exec.Evaluator) *exec.Value {
	left := e.Eval(b.Left)
	if left.IsError() {
		return left
	}
	right := e.Eval(b.Right)
	if right.IsError() {
		return right
	}
	switch b.Operator.Token.Type {
	case tokens.Multiply:
		if left.IsString() && !right.IsFloat() {
			if times := right.Integer(); times < 0 || times > templateLimit/max(1, len(left.String())) {
				return exec.AsValue(templateTooLarge)
			}
		}
	case tokens.Addition, tokens.Tilde:
		if left.IsString() || right.IsString() || b.Operator.Token.Type == tokens.Tilde {
			if len(left.String())+len(right.String()) > templateLimit {
				return exec.AsValue(templateTooLarge)
			}
		} else if left.IsList() && right.IsList() && left.Len()+right.Len() > maxItems {
			return exec.AsValue(templateTooLarge)
		}
	}
	x := *b.BinaryExpression
	x.Left, x.Right = operand{x.Left, left}, operand{x.Right, right}
	return e.Eval(&x)
}

func methodAllowed(name string) bool {
	m := environment.Methods
	return m.Str.Exists(name) || m.Dict.Exists(name) || m.List.Exists(name) || m.Bool.Exists(name) || m.Int.Exists(name) || m.Float.Exists(name)
}
