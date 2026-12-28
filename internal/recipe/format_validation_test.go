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
		{"json", `{"tag":"ok","count":3}`, true, false},
		{"json", `{"bad":3,}`, false, false},
		{"json", `true null`, false, false},
		{"markdown", "# Heading\n\n~~~py\npass\n~~~", true, false},
		{"markdown", "> ~~~~py\n> pass\n> ~~~", false, false},
		{"markdown", "    ", false, false},
		{"typescript:syntax:module", "export const twice = (n:number) => n*2", true, false},
		{"ts:syntax:snippet", "return 123;", true, false},
		{"typescript:syntax+lint:auto", "return 123;", true, false},
		{"ts:syntax:module", "return 123;", false, false},
		{"tsx:syntax:module", "export const Page = () => <div/>", true, false},
		{"jsx:syntax:auto", "const node = <div>", false, false},
		{"javascript:syntax:module", "const answer: number = 1", false, false},
		{"js:lint:module", "const unused = 1; debugger;", true, true},
		{"js:lint:module", "let n=3;n=n;", false, false},
		{"js:syntax+lint:module", "export function f(a){return a; a+=1;}", false, false},
		{"js:syntax+lint:module", "export function f(){const x=1; return ()=>x}", true, false},
	} {
		t.Run(tt.tag, func(t *testing.T) {
			lang, options, _ := strings.Cut(tt.tag, ":")
			mode, shape, _ := strings.Cut(options, ":")
			cfg := Map{
				"validator_type":   "code",
				"validator_params": Map{"code_lang": lang, "validation_mode": mode, "code_shape": shape},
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
	for _, params := range []Map{{"code_lang": "open"}, {"code_lang": "js", "code_shape": "hook"}, {"code_lang": "js", "validation_mode": "execute"}} {
		if _, e := compileCheck(Map{"validator_type": "code", "validator_params": params}); e == nil {
			t.Fatal(params)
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
