package native

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func decisionFixture(t *testing.T, s *Service) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"model.safetensors", "rl_agent_config.json", "encoder/config.json", "tokenizer/tokenizer.json"} {
		file := join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return str(agentAPI(t, s, "POST", "settings/systemone", M{"name": "sample", "model": dir}, 200), "id")
}

func TestDecisionPreview(t *testing.T) {
	s := testService(t)
	id := decisionFixture(t, s)
	const base = "settings/systemone"
	const preview = base + "/preview"
	payload := M{
		"model":     id,
		"state":     "note 'end'\nBQTRAIN_JSON\n$USER",
		"questions": M{"ready": M{"type": "noul", "instructions": "Ready?"}},
		"api_key":   "must-not-appear",
	}
	first := agentAPI(t, s, "POST", preview, payload, 200)
	if first["curl"] != nil || first["published"] != false {
		t.Fatal(first)
	}
	agentAPI(t, s, "PATCH", base, M{"id": id, "default": true}, 400)
	agentAPI(t, s, "PATCH", base, M{"id": id, "publish": true}, 200)
	result := agentAPI(t, s, "POST", preview, payload, 200)
	script := str(result, "curl")
	if !strings.Contains(script, "$BQTRAIN_API_KEY") || strings.Count(script, "\nBQTRAIN_JSON\n") != 1 ||
		strings.Contains(encode(result), "must-not-appear") ||
		!strings.Contains(script, "<<'BQTRAIN_JSON'") {
		t.Fatal(script)
	}
	var body M
	lines := strings.Split(strings.TrimSpace(script), "\n")
	if json.Unmarshal([]byte(lines[len(lines)-2]), &body) != nil || body["state"] != payload["state"] ||
		body["model"] != id {
		t.Fatal("invalid request example")
	}
	payload["images"] = []any{"data:image/png;base64,QQ=="}
	agentAPI(t, s, "POST", preview, payload, 400)
	delete(payload, "images")
	payload["questions"] = M{"bad": M{"type": "choice", "instructions": "Pick", "criteria": M{"one": "only"}}}
	agentAPI(t, s, "POST", preview, payload, 400)
	if s.trainingBusy() {
		t.Fatal("preview started inference")
	}
}

func TestDefaultDecisionClient(t *testing.T) {
	s, _ := trainingFixture(t)
	first, second := decisionFixture(t, s), decisionFixture(t, s)
	const base = "settings/systemone"
	for _, id := range []string{first, second} {
		agentAPI(t, s, "PATCH", base, M{"id": id, "publish": true, "default": true}, 200)
		if s.defaultDecision() != id {
			t.Fatal("wrong default")
		}
	}
	count := 0
	for _, v := range s.decisionModels(true) {
		if v["default"] == true {
			count++
		}
	}
	if count != 1 {
		t.Fatal("non-unique default")
	}
	run := func(allowed string, expected int) {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(
			"POST",
			"/v1/systemone",
			strings.NewReader(`{"state":"test","questions":{"a":{"type":"noul","instructions":"Ready?"}}}`),
		)
		s.decisionAPI(w, r, apiGrant{key: []string{allowed}})
		if w.Code != expected {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		if expected == 200 {
			var m M
			if json.Unmarshal(w.Body.Bytes(), &m) != nil || num(obj(m["usage"]), "input_tokens") != 42 ||
				obj(obj(m["answers"])["a"])["noul"] != 0.75 {
				t.Fatal(m)
			}
		}
	}
	run(first, 400)
	run(second, 200)
	agentAPI(t, s, "PATCH", base, M{"id": second, "publish": false}, 200)
	run(second, 400)
	if s.defaultDecision() != "" {
		t.Fatal("stale default")
	}
	agentAPI(t, s, "PATCH", base, M{"id": first, "default": true}, 200)
	agentAPI(t, s, "DELETE", base, M{"id": first}, 200)
	if s.defaultDecision() != "" {
		t.Fatal("deleted default")
	}
}
