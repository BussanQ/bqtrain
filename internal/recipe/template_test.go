package recipe

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestRecipeTemplateScopes(t *testing.T) {
	refs := map[string]bool{}
	src := "{% set label = title.strip() %}{% for item in items %}{{ loop.index }}={{ label }}{{ item.get('value') | upper }};{% endfor %}{{ base * 5 + 1 }} {{ 'x' * 3 }} {{ title | replace('t','y') | trim }}"
	tpl, err := parseTemplate(src, refs)
	if err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(refs)); !slices.Equal(got, []string{"base", "items", "title"}) {
		t.Fatal(got)
	}
	seed := Map{"title": " test ", "items": []any{Map{"value": "a"}, Map{"value": "b"}}, "base": 3}
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			got, err := tpl.render(t.Context(), seed)
			if err != nil || got != "1=testA;2=testB;16 xxx yesy" {
				t.Errorf("output %q err %v", got, err)
			}
		})
	}
	workers.Wait()
	if len(seed) != 3 || len(seed["items"].([]any)) != 2 {
		t.Fatal(seed)
	}
	for _, code := range []string{
		"{% set x = base if enabled else 0 %}{{ x }}",
		"{{ base if enabled else 0 }}",
		"{{ base | int if enabled else 0 }}",
	} {
		exp, err := parseTemplate(code, map[string]bool{})
		if err != nil {
			t.Fatal(code, err)
		}
		v, err := exp.render(t.Context(), Map{"base": 12, "enabled": false})
		if err != nil || v != "0" {
			t.Fatal(code, v, err)
		}
	}
}

func TestRecipeTemplateRestrictions(t *testing.T) {
	for _, code := range []string{
		"{{ items.append(1) }}", "{{ row.pop('token') }}", "{{ row.clear() }}",
		"{% set row.foo = 3 %}", "{% set row['foo'] = 1 %}",
		"{% set x %}capture{% endset %}", "{% for x in items recursive %}{{ x }}{% endfor %}",
		"{{ self }}", "{% include 'demo.txt' %}", "{{ 'x' | center(99999999) }}",
	} {
		if _, err := parseTemplate(code, map[string]bool{}); err == nil {
			t.Errorf("accepted %s", code)
		}
	}
	for _, code := range []string{
		"{{ 'abc' * 1600000 }}", "{{ (title * n) | length }}", "{{ title | tojson(indent=8000000) }}",
		"{{ title | replace('x', title) }}", "{{ items | join(title) }}",
		"{% for x in items %}{% for y in items %}{% if false %}none{% endif %}{% endfor %}{% endfor %}",
	} {
		tpl, err := parseTemplate(code, map[string]bool{})
		if err != nil {
			t.Fatal(code, err)
		}
		seed := Map{"title": strings.Repeat("x", 8192), "n": 1024, "items": make([]any, 1024)}
		if _, err = tpl.render(t.Context(), seed); err == nil {
			t.Errorf("allowed excessive expansion %s", code)
		}
	}
	tpl, err := parseTemplate("{% for x in items %}{{ x }}{% endfor %}", map[string]bool{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = tpl.render(ctx, Map{"items": []any{"test"}}); err == nil {
		t.Error("ignored cancellation")
	}
}

func TestRecipeTraceNameConflicts(t *testing.T) {
	cfg := example(t, `{"columns":[{"column_type":"llm-text","model_alias":"mdl","name":"msg","with_trace":"all_messages","prompt":"title"}],
	  "model_configs":[{"alias":"mdl","model":"m","provider":"p"}],"model_providers":[{"name":"p","is_local":true}]}`)
	plan, err := Compile(cfg)
	if err != nil || plan.CheckSeed([]string{"msg__trace"}) == nil {
		t.Fatal(err)
	}
	extra := Map{"name": "msg__trace", "column_type": "expression", "expr": "x"}
	cfg["columns"] = append(array(cfg["columns"]), extra)
	if _, err = Compile(cfg); err == nil {
		t.Fatal("accepted duplicate trace column")
	}
	cfg["columns"] = array(cfg["columns"])[:1]
	object(array(cfg["columns"])[0])["prompt"] = "{{ msg__trace }}"
	if _, err = Compile(cfg); err == nil {
		t.Fatal("accepted a cycle through trace")
	}
}
