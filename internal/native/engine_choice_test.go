package native

import (
	"encoding/binary"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestEnginePreferenceRouting(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	s := testService(t)
	dir := join(s.root, "models", "text")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	f := splashFamilies[0]
	cfg := M{"model_type": "qwen3_5", "text_config": M{"hidden_size": f.width, "num_hidden_layers": f.layers, "vocab_size": f.vocab, "max_position_embeddings": f.window, "num_attention_heads": f.heads, "num_key_value_heads": f.kv, "head_dim": f.dim}}
	header := `{"weights":{"dtype":"BF16","shape":[2],"data_offsets":[0,4]}}`
	tensor := binary.LittleEndian.AppendUint64(nil, uint64(len(header)))
	for name, body := range map[string]string{
		"config.json": encode(cfg), "tokenizer_config.json": `{"chat_template":"{{messages}}"}`,
		"tokenizer.json":    `{"model":{"type":"BPE","vocab":{"a":0}}}`,
		"model.safetensors": string(tensor) + header + "test",
	} {
		if err := os.WriteFile(join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	post := func(p string, m M) (any, error) {
		m["model_path"] = dir
		return s.inference(nil, httptest.NewRequest("POST", "/", nil), "inference/"+p, m, nil)
	}
	set := func(k string, v any) {
		t.Helper()
		if e := s.set(k, v); e != nil {
			t.Fatal(e)
		}
	}
	set("bq_runtime", M{"splash": ""})
	set(defaultEngineKey, "splash")
	set(overrides, M{dir: M{"engine": "auto", "max_seq_length": 512}})
	if route, e := post("engine-route", M{"use_saved_settings": true}); e != nil || route.(engineChoice).Engine != "splash" {
		t.Fatal(route, e)
	}
	if why := s.taskStudioReason(s.db, M{"model": dir}); why != "" {
		t.Fatal(why)
	}
	if v, e := post("models", M{}); e != nil || !strings.Contains(encode(v), `"engine":"splash"`) {
		t.Fatal(v, e)
	}
	for _, p := range []string{"validate", "load"} {
		if _, e := post(p, M{"use_saved_settings": true}); e == nil || !strings.Contains(e.Error(), "已禁用") {
			t.Fatal(p, e)
		}
	}
	if _, e := post("estimate-memory", M{}); e != nil {
		t.Fatal(e)
	}
	if _, e := s.scheduledAnswer(t.Context(), M{"model": dir}, M{"load": true}); e == nil || !strings.Contains(e.Error(), "已禁用") {
		t.Fatal(e)
	}
	if len(s.jobs) != 0 {
		t.Fatal("passive draft transfer")
	}
	set(overrides, M{dir: M{"engine": "mlx-lm"}})
	if v, e := post("engine-route", M{}); e != nil || v.(engineChoice).Engine != "mlx-lm" {
		t.Fatal(v, e)
	}
	if _, e := post("load", M{"use_saved_settings": true, "expected_engine": "splash"}); e == nil || !strings.Contains(e.Error(), "已变化") {
		t.Fatal(e)
	}
	set(defaultEngineKey, "llama.cpp")
	if v, e := post("engine-route", M{"engine": "auto", "use_saved_settings": true}); e != nil || v.(engineChoice).Engine != "studio" || v.(engineChoice).Reason == "" {
		t.Fatal(v, e)
	}
	if v, _ := s.override(dir, ""); v["engine"] != "mlx-lm" {
		t.Fatal("resolved choice persisted", v)
	}
}

func TestEnginePreferenceAccess(t *testing.T) {
	s := testService(t)
	req := httptest.NewRequest("PUT", "/", nil)
	for _, bad := range []any{"studio", "", nil, "llama", true, []any{"splash"}} {
		if _, err := s.defaultEngineSettings(req, M{"engine": bad}); err == nil {
			t.Fatal(bad)
		}
	}
	s.OwnerActive = func() bool { return false }
	for _, p := range []string{"settings/default-engine", "settings/native-runtime", "settings/llama-cpp-path", "llama/backend"} {
		for _, method := range []string{"GET", "PUT"} {
			if _, err := s.route(nil, httptest.NewRequest(method, "/", nil), p, M{"engine": "splash"}, nil, 0); err != noAccess {
				t.Fatal(method, p, err)
			}
		}
	}
	if _, err := s.inference(nil, httptest.NewRequest("POST", "/", nil), "inference/engine-route", M{"model_path": "foo/bar"}, nil); err != noAccess {
		t.Fatal(err)
	}
	if s.defaultEngine() != "auto" {
		t.Fatal("unauthorized change")
	}
}
