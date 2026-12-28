package recipe

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A Plan is immutable after compilation and may be reused by concurrent rows.
type Plan struct {
	Columns    []*Column
	Seed       Map
	processors []processor
	seedRefs   map[string]bool
}

type Column struct {
	Name, Kind                     string
	Config, Provider, Model, Tools Map
	Schema                         *jsonschema.Schema
	check                          *formatCheck
	refs                           map[string]bool
	expression, prompt, system     template
	sample                         sampler
	conditions                     []conditional
}
type conditional struct {
	condition template
	sample    sampler
}
type processor struct {
	name      string
	drop      []string
	shape     Map
	templates map[string]template
}

type Output struct {
	Checks     map[string]bool
	FilteredBy string
	Row        Map
	Artifacts  map[string]Map
}
type Call struct {
	Column         *Column
	Prompt, System string
	Row            Map
}
type Invoke func(context.Context, Call) (value any, extra Map, err error)

var identifier = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*$`)

func indexBy(values any, field string) (map[string]Map, error) {
	out := make(map[string]Map)
	if values != nil && array(values) == nil {
		return nil, fmt.Errorf("%s 配置应为数组", field)
	}
	for _, v := range array(values) {
		m := object(v)
		name := get(m, field)
		if strings.TrimSpace(name) == "" || out[name] != nil {
			return nil, fmt.Errorf("%s 不能为空或重复：%s", field, name)
		}
		out[name] = m
	}
	return out, nil
}

func Compile(config Map) (*Plan, error) {
	cols := array(config["columns"])
	if len(cols) < 1 || len(cols) > 512 {
		return nil, errors.New("配方需要 1 至 512 个生成列")
	}
	models, err := indexBy(config["model_configs"], "alias")
	if err != nil {
		return nil, err
	}
	providers, err := indexBy(config["model_providers"], "name")
	if err != nil {
		return nil, err
	}
	tools, err := indexBy(config["tool_configs"], "tool_alias")
	if err != nil {
		return nil, err
	}
	mcp, err := indexBy(config["mcp_providers"], "name")
	if err != nil {
		return nil, err
	}
	for alias, t := range tools {
		for _, v := range array(t["providers"]) {
			name, _ := v.(string)
			if mcp[name] == nil {
				return nil, fmt.Errorf("工具集 %s 引用了未配置的服务 %s", alias, name)
			}
		}
	}
	plan := &Plan{Seed: object(config["seed_config"]), seedRefs: map[string]bool{}}
	if err := validateSeed(plan.Seed); err != nil {
		return nil, err
	}
	byName := map[string]*Column{}
	var ordered []*Column
	kept := 0
	for i, v := range cols {
		cfg := object(v)
		name := get(cfg, "name")
		if !identifier.MatchString(name) || len(name) > 512 || byName[name] != nil {
			return nil, fmt.Errorf("第 %d 列名称无效或重复：%s", i+1, name)
		}
		c := &Column{Name: name, Kind: get(cfg, "column_type"), Config: cfg, refs: map[string]bool{}}
		if cfg["drop"] != true {
			kept++
		}
		c.Model = models[get(cfg, "model_alias")]
		c.Provider = providers[get(c.Model, "provider")]
		if alias := get(cfg, "tool_alias"); alias != "" {
			c.Tools = tools[alias]
			if c.Tools == nil {
				return nil, fmt.Errorf("%s 未找到工具集 %s", name, alias)
			}
		}
		if e := c.compile(); e != nil {
			return nil, fmt.Errorf("%s：%w", name, e)
		}
		for _, key := range c.outputNames() {
			if byName[key] != nil {
				return nil, fmt.Errorf("输出列名称冲突：%s", key)
			}
			byName[key] = c
		}
		ordered = append(ordered, c)
	}
	if kept == 0 {
		return nil, errors.New("请至少保留一个生成列")
	}
	visited := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		c := byName[name]
		if c == nil {
			if plan.Seed == nil {
				return fmt.Errorf("引用了不存在的列 %q", name)
			}
			plan.seedRefs[name] = true
			return nil
		}
		// A trace or reasoning field resolves to the same producer. Use its
		// primary name for cycle detection and invoke the producer only once.
		name = c.Name
		if done, seen := visited[name]; seen {
			if !done {
				return fmt.Errorf("%s 存在循环引用", name)
			}
			return nil
		}
		visited[name] = false
		for _, dep := range slices.Sorted(maps.Keys(c.refs)) {
			if err := visit(dep); err != nil {
				return err
			}
		}
		visited[name] = true
		plan.Columns = append(plan.Columns, c)
		return nil
	}
	for _, c := range ordered {
		if err := visit(c.Name); err != nil {
			return nil, err
		}
	}
	ps, err := indexBy(config["processors"], "name")
	if err != nil {
		return nil, err
	}
	for _, v := range array(config["processors"]) {
		name := get(object(v), "name")
		if !identifier.MatchString(name) || len(name) > 128 || byName[name] != nil {
			return nil, fmt.Errorf("处理器名称无效或已占用：%s", name)
		}
		cfg := ps[name]
		proc := processor{name: name, templates: map[string]template{}}
		refs := map[string]bool{}
		switch get(cfg, "processor_type") {
		case "drop_columns":
			for _, v := range array(cfg["column_names"]) {
				n, _ := v.(string)
				if n == "" {
					return nil, errors.New("待移除列名称无效")
				}
				proc.drop = append(proc.drop, n)
				refs[n] = true
			}
			if len(proc.drop) == 0 {
				return nil, fmt.Errorf("%s 需要指定待移除列", name)
			}
		case "schema_transform":
			proc.shape = object(cfg["template"])
			if len(proc.shape) == 0 {
				return nil, fmt.Errorf("%s 缺少结构转换模板", name)
			}
			if err := proc.compile(proc.shape, refs); err != nil {
				return nil, fmt.Errorf("%s：%w", name, err)
			}
		default:
			return nil, fmt.Errorf("%s 处理器类型不受支持", name)
		}
		for ref := range refs {
			if err := visit(ref); err != nil {
				return nil, err
			}
		}
		plan.processors = append(plan.processors, proc)
	}
	return plan, nil
}

func (c *Column) outputNames() []string {
	names := []string{c.Name}
	if strings.HasPrefix(c.Kind, "llm-") {
		if c.Config["extract_reasoning_content"] == true {
			names = append(names, c.Name+"__reasoning_content")
		}
		if trace := get(c.Config, "with_trace"); trace == "all_messages" || trace == "last_message" {
			names = append(names, c.Name+"__trace")
		}
	}
	return names
}

func (p *Plan) CheckSeed(columns []string) error {
	for _, c := range p.Columns {
		for _, key := range c.outputNames() {
			if slices.Contains(columns, key) {
				return fmt.Errorf("生成列 %s 与种子数据的字段重名", key)
			}
		}
	}
	for k := range p.seedRefs {
		if !slices.Contains(columns, k) {
			return fmt.Errorf("种子数据缺少字段 %s", k)
		}
	}
	return nil
}

func (p *processor) compile(v any, refs map[string]bool) error {
	switch t := v.(type) {
	case string:
		tpl, e := parseTemplate(t, refs)
		if e != nil {
			return e
		}
		p.templates[t] = tpl
	case Map:
		for _, x := range t {
			if err := p.compile(x, refs); err != nil {
				return err
			}
		}
	case []any:
		for _, x := range t {
			if err := p.compile(x, refs); err != nil {
				return err
			}
		}
	}
	return nil
}

type offlineSchema struct{}

func (offlineSchema) Load(string) (any, error) {
	return nil, errors.New("请将引用的 JSON Schema 一并放入配方")
}

// CompileLocalSchema checks a schema without resolving files or network URLs.
func CompileLocalSchema(v any) (*jsonschema.Schema, error) { return compileSchema(v) }
func compileSchema(v any) (*jsonschema.Schema, error) {
	if len(object(v)) == 0 {
		return nil, errors.New("请提供有效的 JSON Schema")
	}
	compiler := jsonschema.NewCompiler()
	compiler.UseLoader(offlineSchema{})
	const location = "https://bqtrain.invalid/schema"
	if err := compiler.AddResource(location, v); err != nil {
		return nil, err
	}
	return compiler.Compile(location)
}

func (c *Column) compile() error {
	m := c.Config
	var err error
	switch c.Kind {
	case "sampler":
		c.sample, err = compileSampler(m, c.refs)
		if err != nil {
			return err
		}
		conditions := object(m["conditional_params"])
		for _, key := range slices.Sorted(maps.Keys(conditions)) {
			expression := key
			if !strings.Contains(key, "{{") {
				expression = "{{ " + key + " }}"
			}
			cond, e := parseTemplate(expression, c.refs)
			if e != nil {
				return e
			}
			alt, e := compileSampler(Map{"sampler_type": m["sampler_type"], "params": conditions[key]}, c.refs)
			if e != nil {
				return e
			}
			c.conditions = append(c.conditions, conditional{cond, alt})
		}
	case "expression":
		if get(m, "expr") == "" {
			return errors.New("表达式不能为空")
		}
		if !slices.Contains(
			[]string{"", "str", "string", "int", "int64", "bool", "float", "float64", "json", "list", "dict"},
			get(m, "dtype"),
		) {
			return errors.New("表达式的结果类型无效")
		}
		c.expression, err = parseTemplate(get(m, "expr"), c.refs)
	case "validation":
		if len(array(m["target_columns"])) == 0 || len(array(m["target_columns"])) > 128 {
			return errors.New("请选择待校验列")
		}
		for _, v := range array(m["target_columns"]) {
			name, _ := v.(string)
			if name == "" {
				return errors.New("待校验列无效")
			}
			c.refs[name] = true
		}
		params := object(m["validator_params"])
		switch get(m, "validator_type") {
		case "code", "json", "markdown", "local_callable":
			c.check, err = compileCheck(m)
		case "remote":
			if get(params, "endpoint_url") == "" {
				return errors.New("请填写远程校验器地址")
			}
			if params["output_schema"] != nil {
				c.Schema, err = compileSchema(params["output_schema"])
			}
		default:
			return errors.New("不支持此校验器")
		}
	case "llm-text", "llm-code", "llm-structured", "llm-judge", "embedding", "image":
		if c.Model == nil || c.Provider == nil || get(c.Model, "model") == "" {
			return errors.New("模型别名、提供商或模型名称无效")
		}
		if c.Kind == "embedding" {
			source := get(m, "target_column")
			if source == "" {
				return errors.New("请选择嵌入输入列")
			}
			c.refs[source] = true
			break
		}
		if get(m, "prompt") == "" {
			return errors.New("请填写提示词")
		}
		c.prompt, err = parseTemplate(get(m, "prompt"), c.refs)
		if err != nil {
			return err
		}
		c.system, err = parseTemplate(get(m, "system_prompt"), c.refs)
		if err != nil {
			return err
		}
		for _, v := range array(m["multi_modal_context"]) {
			key := get(object(v), "column_name")
			if key == "" || get(object(v), "modality") != "image" {
				return errors.New("参考图像列配置无效")
			}
			c.refs[key] = true
		}
		switch c.Kind {
		case "llm-structured":
			c.Schema, err = compileSchema(m["output_format"])
		case "llm-judge":
			scores, e := indexBy(m["scores"], "name")
			if e != nil || len(scores) == 0 {
				return errors.New("评分标准无效")
			}
			for _, score := range scores {
				if len(object(score["options"])) == 0 {
					return errors.New("请为每个评分标准提供候选分数")
				}
			}
		}
	default:
		return fmt.Errorf("暂不支持列类型 %q", c.Kind)
	}
	return err
}

func (c *Column) evaluate(ctx context.Context, row Map, invoke Invoke) (any, Map, error) {
	switch c.Kind {
	case "sampler":
		draw := c.sample
		for _, cond := range c.conditions {
			text, e := cond.condition.render(ctx, row)
			if e != nil {
				return nil, nil, e
			}
			flag, e := strconv.ParseBool(strings.TrimSpace(text))
			if e != nil {
				return nil, nil, errors.New("采样条件应返回布尔值")
			}
			if flag {
				draw = cond.sample
				break
			}
		}
		v, err := draw(row)
		return v, nil, err
	case "expression":
		text, err := c.expression.render(ctx, row)
		if err != nil {
			return nil, nil, err
		}
		v, err := convert(text, get(c.Config, "dtype"))
		return v, nil, err
	case "validation":
		if c.check != nil {
			return c.check.validate(ctx, c.Config, row), nil, ctx.Err()
		}
	}
	if invoke == nil {
		return nil, nil, errors.New("尚未连接生成服务")
	}
	prompt, err := c.prompt.render(ctx, row)
	if err != nil {
		return nil, nil, err
	}
	system, err := c.system.render(ctx, row)
	if err != nil {
		return nil, nil, err
	}
	return invoke(ctx, Call{c, prompt, system, row})
}

func (p *Plan) Generate(ctx context.Context, seed Map, invoke Invoke) (result Output, err error) {
	row := Map{}
	maps.Copy(row, seed)
	col := ""
	defer func() {
		if recover() != nil {
			err = fmt.Errorf("%s：无法执行表达式或采样操作", col)
		}
	}()
	for _, c := range p.Columns {
		col = c.Name
		if err := ctx.Err(); err != nil {
			return Output{}, err
		}
		value, extra, e := c.evaluate(ctx, row, invoke)
		if e != nil {
			return Output{}, fmt.Errorf("%s：%w", col, e)
		}
		if c.Kind == "validation" {
			if result.Checks == nil {
				result.Checks = map[string]bool{}
			}
			valid := object(value)["is_valid"] == true
			result.Checks[c.Name] = valid
			if !valid && c.Config["filter_invalid"] == true {
				result.FilteredBy = c.Name
				return result, nil
			}
		}
		row[col] = value
		maps.Copy(row, extra)
	}
	result.Row = maps.Clone(row)
	for _, c := range p.Columns {
		if c.Config["drop"] == true {
			delete(result.Row, c.Name)
		}
	}
	for _, proc := range p.processors {
		col = proc.name
		for _, key := range proc.drop {
			delete(result.Row, key)
		}
		if proc.shape != nil {
			data, e := transform(ctx, proc.shape, row, proc.templates)
			if e != nil {
				return Output{}, fmt.Errorf("%s：%w", col, e)
			}
			if result.Artifacts == nil {
				result.Artifacts = map[string]Map{}
			}
			result.Artifacts[proc.name] = object(data)
		}
	}
	if len(result.Row) == 0 {
		return Output{}, errors.New("后处理移除了全部列")
	}
	return result, nil
}
