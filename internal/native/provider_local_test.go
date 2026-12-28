package native

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestClaudeProvider(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	t.Setenv("BQTRAIN_CLAUDE_CODE", "")
	bin := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("ANTHROPIC_API_KEY", "must-not-pass")
	t.Setenv("CLAUDE_CODE_MAX_OUTPUT_TOKENS", "64000")
	s := testService(t)
	const path = "providers/claude-code/status"
	probe := func() M { return agentAPI(t, s, "POST", path, M{"confirmed": true}, 200) }
	if probe()["installed"] != false {
		t.Fatal("unexpected external CLI")
	}
	script := func(body string) {
		if err := os.WriteFile(join(bin, "claude"), []byte("#!/bin/sh\nset -e\n[ -z \"$ANTHROPIC_API_KEY\" ]\necho ok >> \"$HOME/invoked\"\n"+body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	script(`echo '{"loggedIn":false,"authMethod":"none","email":"secret@example.org"}'
exit 1`)
	agentAPI(t, s, "GET", path, nil, 400)
	agentAPI(t, s, "POST", path, M{}, 400)
	req := httptest.NewRequest("POST", "/", nil)
	for _, r := range []*http.Request{
		WithClientLocation(req, false, true),
		req.WithContext(context.WithValue(req.Context(), limitedRemoteKey{}, true)),
	} {
		if _, err := s.providers(r, "claude-code/status", M{"confirmed": true}); err != noAccess {
			t.Fatal("remote login check", err)
		}
	}
	member := testService(t)
	member.BindMember(s, "member")
	if _, err := member.providers(req, "claude-code/status", M{"confirmed": true}); err != noAccess {
		t.Fatal("member login check", err)
	}
	s.OwnerActive = func() bool { return false }
	agentAPI(t, s, "POST", path, M{"confirmed": true}, 400)
	s.OwnerActive = nil
	if _, e := os.Stat(join(home, "invoked")); !os.IsNotExist(e) {
		t.Fatal("ran before consent")
	}
	if p := probe(); p["signed_in"] != false || strings.Contains(encode(p), "secret") {
		t.Fatal(p)
	}
	script(`if [ "$3" = auth ] && [ "$4" = status ]; then
        echo '{"loggedIn":true,"email":"secret@example.org","authMethod":"claude.ai","orgId":"secret"}'
        exit 0
    fi
    [ "$1" = --print ] && [ "$CLAUDE_CODE_MAX_OUTPUT_TOKENS" = 24 ] || exit 1
    while [ $# -gt 0 ]; do if [ "$1" = --model ];then [ "$2" = "claude-sonnet-4-6" ];fi;shift;done
    echo '{"type":"result","subtype":"success","result":"fixture reply"}'`)
	if p := probe(); p["method"] != "claude.ai" || p["signed_in"] != true || strings.Contains(encode(p), "secret") {
		t.Fatal(p)
	}
	for _, name := range []string{"--danger", "bad", "claude-model/path", "opus --foo", "claude-..", "claude-q\n"} {
		if validClaudeModel(name) {
			t.Fatal(name)
		}
	}
	p := M{
		"provider_type":     "claude_agent",
		"display_name":      "test",
		"max_output_tokens": 48,
		"models":            []string{"opus[1m]"},
		"available_models":  []string{"sonnet"},
		"manual_models":     []string{"--bad"},
	}
	agentAPI(t, s, "POST", "providers/", p, 400)
	p["manual_models"] = []string{"claude-sonnet-4-6"}
	stored := agentAPI(t, s, "POST", "providers/", p, 200)
	if stored["auth_status"] != "unchecked" || providerOffers(stored, "sonnet") || !providerOffers(stored, "opus[1m]") {
		t.Fatal(stored)
	}
	c, e := s.providerConnection(t.Context(), stored, "")
	if e != nil {
		t.Fatal(e)
	}
	if claudeLimit(stored, M{"max_tokens": 99}) != 48 {
		t.Fatal("provider limit ignored")
	}
	reqData := M{"model": "claude-sonnet-4-6", "messages": []any{M{"role": "user", "content": "test"}}, "max_tokens": 24}
	res, err := c.accountChat(t.Context(), reqData)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if _, err := s.providerConnection(WithClientLocation(req, false, true).Context(), stored, ""); err != noAccess {
		t.Fatal("remote connection", err)
	}
	if _, err := member.providerConnection(t.Context(), stored, ""); err != noAccess {
		t.Fatal("member connection", err)
	}
	agentAPI(t, s, "PUT", "providers/"+str(stored, "id"), M{"is_enabled": false}, 200)
	if _, e := c.accountChat(t.Context(), reqData); e == nil {
		t.Fatal("stale connection")
	}
}

func TestClaudeProviderPolicy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_CLAUDE_CODE", "")
	root := t.TempDir()
	open := func() *Service {
		s, err := New(t.Context(), root, hostenv.Config{}, func(string) {})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	p := M{"provider_type": "claude_agent", "display_name": "saved", "models": []string{"sonnet"}}
	saved := agentAPI(t, s, "POST", "providers/", p, 200)
	id := str(saved, "id")
	const legacy = `{"claude_enabled":false,"cpu_video":true}`
	if _, err := s.db.Exec("INSERT INTO app_settings VALUES('bq_developer', ?, 'legacy')", legacy); err != nil {
		t.Fatal(err)
	}
	s.Close()
	for _, env := range []string{"", "true"} {
		t.Setenv("BQTRAIN_CLAUDE_CODE", env)
		s = open()
		if s.claudeAllowed {
			t.Fatal("old denial overridden", env)
		}
		agentAPI(t, s, "POST", "providers/claude-code/status", M{"confirmed": true}, 400)
		agentAPI(t, s, "POST", "providers/", p, 400)
		agentAPI(t, s, "PUT", "providers/"+id, M{"is_enabled": true}, 400)
		agentAPI(t, s, "POST", "providers/test", M{"provider_id": id}, 400)
		if strings.Contains(encode(s.providerRegistry(httptest.NewRequest("GET", "/", nil))), "claude_agent") {
			t.Fatal("blocked provider offered")
		}
		if view := agentAPI(t, s, "GET", "providers/"+id, nil, 200); view["is_enabled"] != false || view["auth_status"] != "disconnected" {
			t.Fatal(view)
		}
		current, err := providerByID(s.db, id)
		if err != nil || current["is_enabled"] != true || !providerOffers(current, "sonnet") {
			t.Fatal("saved connection changed", current, err)
		}
		if _, err := s.providerConnection(t.Context(), current, ""); err != noAccess {
			t.Fatal("disabled connection", err)
		}
		c := connection{service: s, config: current}
		if _, err := c.accountChat(t.Context(), M{"model": "sonnet", "messages": []any{M{"role": "user", "content": "test"}}}); err != noAccess {
			t.Fatal("disabled chat", err)
		}
		var raw string
		if err := s.db.QueryRow("SELECT value_json FROM app_settings WHERE key='bq_developer' AND updated_at='legacy'").Scan(&raw); err != nil || raw != legacy {
			t.Fatal("legacy data changed", err)
		}
		s.Close()
	}
	for _, env := range []string{"0", "false", "invalid"} {
		t.Setenv("BQTRAIN_CLAUDE_CODE", env)
		if testService(t).claudeAllowed {
			t.Fatal("environment denial ignored", env)
		}
	}
}
