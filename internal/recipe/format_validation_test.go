package recipe

import (
	"strings"
	"testing"
)

func TestRecipeFormatChecks(t *testing.T) {
	for _, tt := range []struct {
		tag, code   string
		valid, warn bool
	}{
		{"unsloth_json_validator", `{"tag":"ok","count":3}`, true, false},
		{"unsloth_json_validator", `{"bad":3,}`, false, false},
		{"unsloth_json_validator", `true null`, false, false},
		{"unsloth_markdown_validator", "# Heading\n\n~~~py\npass\n~~~", true, false},
		{"unsloth_markdown_validator", "> ~~~~py\n> pass\n> ~~~", false, false},
		{"unsloth_markdown_validator", "    ", false, false},
		{"unsloth_oxc_validator:typescript:syntax:module", "export const twice = (n:number) => n*2", true, false},
		{"unsloth_oxc_validator:ts:syntax:snippet", "return 123;", true, false},
		{"unsloth_oxc_validator:typescript:syntax+lint:auto", "return 123;", true, false},
		{"unsloth_oxc_validator:ts:syntax:module", "return 123;", false, false},
		{"unsloth_oxc_validator:tsx:syntax:module", "export const Page = () => <div/>", true, false},
		{"unsloth_oxc_validator:jsx:syntax:auto", "const node = <div>", false, false},
		{"unsloth_oxc_validator:javascript:syntax:module", "const answer: number = 1", false, false},
		{"unsloth_oxc_validator:js:lint:module", "const unused = 1; debugger;", true, true},
		{"unsloth_oxc_validator:js:lint:module", "let n=3;n=n;", false, false},
		{"unsloth_oxc_validator:js:syntax+lint:module", "export function f(a){return a; a+=1;}", false, false},
		{"unsloth_oxc_validator:js:syntax+lint:module", "export function f(){const x=1; return ()=>x}", true, false},
	} {
		t.Run(tt.tag, func(t *testing.T) {
			cfg := Map{
				"validator_type":   "local_callable",
				"validator_params": Map{"validation_function": tt.tag},
				"target_columns":   []any{"field"},
			}
			c, e := compileCheck(cfg)
			if e != nil {
				t.Fatal(e)
			}
			answer := c.validate(t.Context(), cfg, Map{"field": tt.code})
			if answer["is_valid"] != tt.valid || tt.warn != (answer["warning_count"].(int) > 0) {
				t.Error(answer)
			}
			if !tt.valid && get(answer, "error_message") == "" {
				t.Fatal("missing diagnostic")
			}
		})
	}
	for _, tag := range []string{"open", "unsloth_oxc_validator:js:lint:hook", "unsloth_oxc_validator:js:execute", "unsloth_oxc_validator:ts:syntax:module:extra", "unsloth_markdown_validator:hook"} {
		if _, e := compileCheck(Map{"validator_type": "local_callable", "validator_params": Map{"validation_function": tag}}); e == nil {
			t.Fatal(tag)
		}
	}
	if n := openMarkdownFence(strings.Repeat("`", 3) + "js\nok\n" + strings.Repeat("`", 4)); n != 0 {
		t.Fatal(n)
	}
}

func TestRecipeFilterValidation(t *testing.T) {
	cfg := example(
		t,
		`{"columns":[{"name":"bad","column_type":"expression","expr":"{invalid}"},{"name":"test","column_type":"validation","target_columns":["bad"],"validator_type":"json","filter_invalid":true,"drop":true},{"name":"after","column_type":"expression","expr":"{{ invalid_runtime | int }}"}]}`,
	)
	after := object(array(cfg["columns"])[2])
	after["expr"] = "{{ bad | int }}"
	p, e := Compile(cfg)
	if e != nil {
		t.Fatal(e)
	}
	result, e := p.Generate(t.Context(), nil, nil)
	if e != nil || result.FilteredBy != "test" || result.Row != nil || result.Checks["test"] {
		t.Fatal(result, e)
	}
}
