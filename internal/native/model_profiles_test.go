package native

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestModelProfiles(t *testing.T) {
	s := testService(t)
	const endpoint = "settings/model-profiles"
	config := M{
		"engine":                           "mlx-lm",
		"max_seq_length":                   8192,
		"idle_seconds":                     30,
		"hf_token":                         "secret",
		"trust_remote_code":                true,
		"approved_remote_code_fingerprint": "secret",
		"engine_download":                  true,
	}
	v := agentAPI(
		t,
		s,
		"POST",
		endpoint,
		M{"model_id": "demo", "action": "save", "name": "低内存", "always": true, "settings": config},
		200,
	)
	if str(v, "version") == "" || str(v, "always") == "" || strings.Contains(encode(v), "secret") ||
		strings.Contains(encode(v), "download") {
		t.Fatal(v)
	}
	id := str(v, "always")
	s.rememberLaunch("demo", M{"engine": "llama.cpp"})
	current, _ := s.override("demo", "")
	if current["engine"] != "mlx-lm" || num(current, "idle_seconds") != 30 {
		t.Fatal(current)
	}
	change := M{"model_id": "demo", "action": "rename", "id": id, "name": "长对话"}
	agentAPI(t, s, "POST", endpoint, change, 400)
	change["version"] = v["version"]
	v = agentAPI(t, s, "POST", endpoint, change, 200)
	if obj(list(v["profiles"])[0])["name"] != "长对话" {
		t.Fatal(v)
	}
	change["version"], change["action"] = v["version"], "unpin"
	v = agentAPI(t, s, "POST", endpoint, change, 200)
	s.rememberLaunch("demo", M{"engine": "llama.cpp"})
	if active, _ := s.override("demo", ""); active["engine"] != "llama.cpp" {
		t.Fatal(active)
	}
	for _, a := range []string{"pin", "remove"} {
		change["version"], change["action"] = v["version"], a
		v = agentAPI(t, s, "POST", endpoint, change, 200)
	}
	if len(list(v["profiles"])) != 0 || v["always"] != "" {
		t.Fatal(v)
	}
}
func TestPerModelExpiry(t *testing.T) {
	s := testService(t)
	d := time.Minute
	never := time.Duration(0)
	a, ca := context.WithCancel(t.Context())
	b, cb := context.WithCancel(t.Context())
	defer ca()
	defer cb()
	then := time.Now().Add(-2 * time.Minute)
	s.mu.Lock()
	s.idle = 10 * time.Second
	s.models = []*server{
		{id: "A", idleAfter: &d, cancel: ca, lastUsed: then},
		{id: "B", idleAfter: &never, cancel: cb, lastUsed: then},
	}
	s.mu.Unlock()
	s.expireIdle(time.Now())
	if a.Err() == nil || b.Err() != nil {
		t.Fatal("override ignored")
	}
}
