package recipe

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func example(t *testing.T, raw string) Map {
	t.Helper()
	var obj Map
	if err := json.Unmarshal([]byte(raw), &obj); err != nil {
		t.Fatal(err)
	}
	return obj
}

func TestRecipeGraph(t *testing.T) {
	p, err := Compile(example(t, `{"columns":[
  {"name":"instruction","column_type":"expression","expr":"计算 {{ a | int }} + {{ b | int }}。"},
  {"name":"output","column_type":"expression","expr":"{{ (a | int) + (b | int) }}","dtype":"int"},
  {"name":"a","column_type":"sampler","sampler_type":"uniform","params":{"low":1,"high":99,"decimal_places":0},"drop":true},
  {"name":"b","column_type":"sampler","sampler_type":"uniform","params":{"low":1,"high":99,"decimal_places":0},"drop":true}],
  "processors":[{"processor_type":"schema_transform","name":"chat","template":{"messages":[{"role":"user","content":"{{ instruction }}"},{"role":"assistant","content":"{{ output }}"}]}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for range 250 {
		out, e := p.Generate(t.Context(), nil, nil)
		if e != nil {
			t.Fatal(e)
		}
		var a, b int
		n, e := fmt.Sscanf(get(out.Row, "instruction"), "计算 %d + %d。", &a, &b)
		if n != 2 || e != nil || a < 1 || a > 99 || b < 1 || b > 99 || out.Row["output"] != int64(a+b) || len(out.Row) != 2 {
			t.Fatal(out, e)
		}
		messages := array(out.Artifacts["chat"]["messages"])
		if len(messages) != 2 || object(messages[1])["content"] != int64(a+b) {
			t.Fatal(messages)
		}
	}
}

func TestRecipeTemplateAndSeed(t *testing.T) {
	config := example(t, `{"columns":[
  {"column_type":"expression","name":"题目","expr":"{% if 编号 %}{{ 编号 }}-{{ record.name | upper }}{% endif %}"},
  {"column_type":"expression","name":"编号","expr":"{{ id | int }}","dtype":"int"}],
  "seed_config":{"source":{"seed_type":"local","path":"example"},"selection_strategy":{"index":1,"num_partitions":2}},
  "processors":[{"name":"drop","processor_type":"drop_columns","column_names":["record","id"]}]}`)
	p, err := Compile(config)
	if err != nil {
		t.Fatal(err)
	}
	if p.CheckSeed([]string{"id", "record"}) != nil || p.CheckSeed([]string{"id"}) == nil {
		t.Fatal("expected seed field validation")
	}
	rows, err := p.Select([]Map{{"id": 1}, {"id": 4, "record": Map{"name": "ok"}}, {"id": 9}})
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	out, err := p.Generate(t.Context(), rows[0], nil)
	if err != nil || get(out.Row, "题目") != "4-OK" || len(out.Row) != 2 {
		t.Fatal(out, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = p.Generate(ctx, rows[0], nil); err == nil {
		t.Fatal("cancelled row")
	}
}

func TestRecipeRejectsInvalid(t *testing.T) {
	for _, raw := range []string{
		`{"columns":[{"name":"x","column_type":"expression","expr":"{{y}}"},{"name":"y","column_type":"expression","expr":"{{x}}"}]}`,
		`{"columns":[{"name":"bad","column_type":"expression","expr":"{{missing}}"}]}`,
		`{"columns":[{"name":"bad","column_type":"expression","expr":"{% include 'folder/file' %}"}]}`,
		`{"columns":[{"name":"bad","column_type":"expression","expr":"{{ 3 | undefined_filter }}"}]}`,
		`{"columns":[{"name":"u","column_type":"sampler","sampler_type":"uniform","params":{"low":7,"high":1}}]}`,
		`{"columns":[{"name":"x","column_type":"sampler","sampler_type":"category","params":{"values":["a"],"weights":[-1]}}]}`,
		`{"columns":[{"name":"x","column_type":"llm-text","model_alias":"no","prompt":"hello"}]}`,
	} {
		if _, e := Compile(example(t, raw)); e == nil {
			t.Error(raw)
		}
	}
	if _, e := compileSchema(Map{"$ref": "file:///etc/passwd"}); e == nil {
		t.Fatal("external schema allowed")
	}
}

func TestRecipeSamplingAndValidation(t *testing.T) {
	cfg := example(t, `{"columns":[
 {"name":"series","column_type":"sampler","sampler_type":"category","params":{"values":["a","b"],"weights":[1,0]}},
 {"name":"sub","column_type":"sampler","sampler_type":"subcategory","params":{"category":"series","values":{"a":["z"]}}},
 {"name":"start","column_type":"sampler","sampler_type":"datetime","params":{"start":"2026-12-31","end":"2026-12-31"}},
 {"name":"end","column_type":"sampler","sampler_type":"timedelta","params":{"reference_column_name":"start","dt_min":1,"dt_max":1}},
 {"name":"python","column_type":"expression","expr":"def test(name):\n    return f'hello {name}'"},
 {"name":"check","column_type":"validation","validator_type":"code","target_columns":["python"],"validator_params":{"code_lang":"python"}},
 {"name":"broken","column_type":"expression","expr":"SELECT FROM WHERE"},
 {"name":"sql","column_type":"validation","validator_type":"code","target_columns":["broken"],"validator_params":{"code_lang":"sql:sqlite"}}
 ]}`)
	p, e := Compile(cfg)
	if e != nil {
		t.Fatal(e)
	}
	out, e := p.Generate(t.Context(), nil, nil)
	m := out.Row
	if e != nil || m["sub"] != "z" || m["end"] != "2027-01-01" || object(m["check"])["is_valid"] != true || object(m["sql"])["is_valid"] != false {
		t.Fatal(m, e)
	}
	for _, name := range []string{"uuid", "gaussian", "bernoulli_mixture", "scipy", "binomial", "poisson", "person", "person_from_faker", "bernoulli"} {
		t.Run(name, func(t *testing.T) {
			s, e := compileSampler(Map{"sampler_type": name, "params": Map{"p": 1.0, "mean": 2.0, "stddev": 0.5, "dist_name": "norm", "n": 7.0, "prefix": "test-", "locale": "zh_CN"}}, map[string]bool{})
			if e != nil {
				t.Fatal(e)
			}
			val, e := s(nil)
			if e != nil || val == nil || name == "uuid" && !strings.HasPrefix(val.(string), "test-") || slices.Contains([]string{"person", "person_from_faker"}, name) && object(val)["name"] == nil {
				t.Fatal(val, e)
			}
		})
	}
}
