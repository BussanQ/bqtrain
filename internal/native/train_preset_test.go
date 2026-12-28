package native

import (
	"strings"
	"testing"
)

func TestTrainingYAML(t *testing.T) {
	v, e := trainingPreset(
		M{
			"yaml": "model_name: demo/one\nlearning_rate: 2.5e-4\nmax_steps: 4\ntrust_remote_code: true\nnested:\n  - hf_token: secret\n    temperature: 0.2\n",
		},
	)
	if e != nil {
		t.Fatal(e)
	}
	again, e := trainingPreset(M{"yaml": v["yaml"]})
	if e != nil || str(again, "yaml") != str(v, "yaml") || strings.Contains(encode(v), "secret") ||
		strings.Contains(encode(v), "trust_remote_code") ||
		num(obj(v["config"]), "max_steps") != 4 {
		t.Fatal(v, e)
	}
	for _, raw := range []string{"a: !!python/object:bad {}", "a: .nan", "a: &t [1]\nb: *t", "a: 1\n---\nb: 2", "x: 1\nx: 2", "1: x", "__proto__: 2", "[1]"} {
		if _, e = trainingPreset(M{"yaml": raw}); e == nil {
			t.Fatal("accepted", raw)
		}
	}
}
