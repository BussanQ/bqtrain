package native

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestAPILocalRegistration(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	s := testService(t)
	base := join(s.root, "models")
	if e := os.MkdirAll(base, 0700); e != nil {
		t.Fatal(e)
	}
	for _, variant := range []string{"Q4_K_M", "Q8_0"} {
		if e := os.WriteFile(join(base, "model-"+variant+".gguf"), []byte("GGUF"+strings.Repeat("a", 100)), 0600); e != nil {
			t.Fatal(e)
		}
	}
	s.invalidate()
	const endpoint = "settings/client-access"
	get := func() M { return agentAPI(t, s, "GET", endpoint+"?candidates=true", nil, 200) }
	if n := len(list(get()["candidates"])); n != 2 {
		t.Fatal("inventory", n)
	}
	candidate := obj(list(get()["candidates"])[0])
	model := str(candidate, "id")
	if model == "" || candidate["engine"] != "llama.cpp" {
		t.Fatal(candidate)
	}
	post := M{
		"action":      "register",
		"id":          model,
		"stamp":       candidate["stamp"],
		"engine":      "llama.cpp",
		"alias":       "fixture",
		"cache":       "q4_0",
		"context":     512,
		"speculative": "off",
	}
	data := agentAPI(t, s, "POST", endpoint, post, 200)
	item := obj(obj(data["models"])[model])
	opts := registeredOptions(item)
	if obj(data["aliases"])[model] != "fixture" || opts["cache_type_kv"] != "q4_0" || opts["speculative_type"] != "off" ||
		opts["spec_draft_model"] != "" ||
		num(opts, "max_seq_length") != 512 ||
		opts["task_local_only"] != true {
		t.Fatal(opts)
	}
	if len(s.apiSwitches()) != 0 {
		t.Fatal("unexpected policy enable")
	}
	other := obj(list(get()["candidates"])[1])
	post["id"], post["stamp"] = other["id"], other["stamp"]
	agentAPI(t, s, "POST", endpoint, post, 400)
	if len(obj(get()["models"])) != 1 {
		t.Fatal("partial registration")
	}
	post["alias"] = "other"
	post["cache"] = "forbidden"
	agentAPI(t, s, "POST", endpoint, post, 400)
	post["cache"] = "auto"
	post["stamp"] = "stale"
	agentAPI(t, s, "POST", endpoint, post, 400)
	agentAPI(t, s, "PUT", endpoint, M{"origins": []string{}, "auto_switch": true}, 200)
	if len(s.apiSwitches()) != 1 {
		t.Fatal("expected registered entry only")
	}
	agentAPI(t, s, "PUT", endpoint, M{"origins": []string{}, "auto_switch": true, "all_local": true}, 200)
	if len(s.apiSwitches()) != 2 {
		t.Fatal("expected both models")
	}
	denied := apiGrant{key: []string{"another"}}
	if id, _ := resolveSwitch(s.apiSwitches(), obj(data["aliases"]), "fixture", denied); id != "" {
		t.Fatal("rule bypass")
	}
	if id, _ := resolveSwitch(s.apiSwitches(), obj(data["aliases"]), "fixture", apiGrant{key: []string{model}}); id != model {
		t.Fatal(id)
	}
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	if e := os.WriteFile(str(item, "path"), []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := s.ensureAPIModel(req, "fixture", obj(data["aliases"]), apiGrant{}); e == nil ||
		!strings.Contains(e.Error(), "已变更") {
		t.Fatal(e)
	}
}
func TestAPIDownloadAuthorization(t *testing.T) {
	s := testService(t)
	const endpoint = "settings/client-access"
	values := M{"origins": []string{}, "auto_switch": true, "download_gguf": true}
	agentAPI(t, s, "PUT", endpoint, values, 400)
	values["confirm_download"] = true
	policy := agentAPI(t, s, "PUT", endpoint, values, 200)
	r := httptest.NewRequest("POST", "/v1/chat/completions?ignored=token", nil)
	const name = "demo/weights-GGUF:Q4_K_M"
	if downloadRequestAllowed(r, policy, apiGrant{}, name) {
		t.Fatal("keyless download")
	}
	r.Header.Set("Authorization", "Bearer fixture")
	r.Header.Set("X-HF-Token", "untrusted")
	if q := apiLoadRequest(r); len(q.Header) != 0 || q.URL.RawQuery != "" {
		t.Fatal("untrusted header forwarded")
	}
	if !downloadRequestAllowed(r, policy, apiGrant{key: []string{"demo/*"}}, name) {
		t.Fatal("authorized download")
	}
	for _, id := range []string{"/tmp/x.gguf", "demo/repo:../x.gguf", "demo/repo:Q4--flag", "../repo", "demo/repo:", "demo/repo@version", "file:///tmp"} {
		if downloadRequestAllowed(r, policy, apiGrant{}, id) {
			t.Fatal(id)
		}
	}
	for _, grant := range []apiGrant{{preview: true}, {key: []string{"other/*"}}, {resident: &server{}}, {member: []string{"one/id"}}} {
		if downloadRequestAllowed(r, policy, grant, name) {
			t.Fatal(grant)
		}
	}
}
func TestAPIAutomaticExpiry(t *testing.T) {
	s := testService(t)
	agentAPI(t, s, "PUT", "settings/client-access", M{"origins": []string{}, "idle_api_only": true}, 200)
	now := time.Now()
	auto, ca := context.WithCancel(t.Context())
	manual, cm := context.WithCancel(t.Context())
	defer cm()
	defer ca()
	s.mu.Lock()
	s.idle = time.Minute
	s.models = []*server{
		{id: "automatic", apiLoaded: true, lastUsed: now.Add(-2 * time.Minute), cancel: ca},
		{id: "manual", lastUsed: now.Add(-2 * time.Minute), cancel: cm},
	}
	s.mu.Unlock()
	s.expireIdle(now)
	if auto.Err() == nil || manual.Err() != nil {
		t.Fatal("unexpected expiration")
	}
}
