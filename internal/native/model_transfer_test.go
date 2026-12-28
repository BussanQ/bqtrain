package native

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelProfileTransfer(t *testing.T) {
	s := testService(t)
	s.training.cards = []M{{"index": 0}, {"index": 1}}
	const endpoint = "settings/model-profile-transfer"
	input := M{
		"engine":                   "llama.cpp",
		"n_parallel":               2,
		"max_seq_length":           2048,
		"gpu_ids":                  []int{1, 0},
		"tensor_split":             []int{2, 1},
		"tensor_parallel":          true,
		"cache_type_kv":            "q8_0",
		"model_path":               "/private/model",
		"hf_token":                 "private",
		"chat_template_override":   "private",
		"reasoning_budget_message": "private",
		"llama_extra_args":         []string{"--lora", "/private/lora.gguf"},
		"trust_remote_code":        true,
		"permission_mode":          "full",
	}
	share := agentAPI(t, s, "POST", endpoint, M{"action": "share", "settings": input}, 200)
	if num(share, "omitted") != 7 || !strings.HasPrefix(str(share, "link"), profileLink) ||
		strings.Contains(encode(share), "private") ||
		obj(share["settings"])["kv_cache_dtype"] != "q8_0" {
		t.Fatal(share)
	}
	for _, key := range []string{"link", "json"} {
		preview := agentAPI(t, s, "POST", endpoint, M{"action": "preview", "data": share[key]}, 200)
		if encode(preview["settings"]) != encode(share["settings"]) || len(obj(preview["adjusted"])) != 0 {
			t.Fatal(preview)
		}
	}
	s.training.cards = []M{{"index": 0}}
	preview := agentAPI(t, s, "POST", endpoint, M{"action": "preview", "data": share["link"]}, 200)
	if len(obj(preview["adjusted"])) != 3 || obj(preview["settings"])["gpu_ids"] != nil ||
		obj(preview["settings"])["tensor_split"] != nil ||
		num(obj(preview["settings"]), "max_seq_length") != 2048 {
		t.Fatal(preview)
	}
	if len(obj(s.get(overrides, nil))) != 0 {
		t.Fatal("preview changed launch settings")
	}
	for _, settings := range []string{
		`{"n_ctx":1}`, `{"n_parallel":null}`, `{"gpu_ids":[1,1]}`, `{"tensor_split":[1,2]}`, `{"gpu_ids":[1,0],"tensor_split":[1]}`,
		`{"n_batch":8,"n_ubatch":16}`, `{"hf_token":"secret"}`, `{"engine":"unknown"}`, `{"model_path":"/foo"}`,
		`{"max_seq_length":10,"max_seq_length":20}`, `{"enable_tools":true}`, `{"llama_extra_args":["--no-jinja"]}`,
	} {
		raw := `{"type":"bqtrain.model-settings","version":1,"settings":` + settings + "}"
		agentAPI(t, s, "POST", endpoint, M{"action": "preview", "data": raw}, 400)
	}
	for _, raw := range []string{"http://example.org/profile", profileLink + "++", strings.Repeat("x", 32769), `{"type":"bqtrain.model-settings","version":2,"settings":{"engine":"auto"}}`} {
		agentAPI(t, s, "POST", endpoint, M{"action": "preview", "data": raw}, 400)
	}
	req := httptest.NewRequest("POST", "/", nil)
	if _, err := s.modelTransfer(req.WithContext(context.WithValue(req.Context(), limitedRemoteKey{}, true)), M{}); err != noAccess {
		t.Fatal(err)
	}
}
