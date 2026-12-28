package native

import (
	"context"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDeveloperOptions(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv(cpuVideoEnv, "")
	t.Setenv(localClaudeEnv, "")
	s := testService(t)
	const path = "settings/developer"
	check := func() M { return agentAPI(t, s, "GET", path, nil, 200) }
	s.training.device = "cpu"
	if p := check(); p["installed"] != false || p["cpu_video"] != false || p["needs_cpu_video"] != true ||
		p["claude_enabled"] != true {
		t.Fatal(p)
	}
	if _, err := s.videoPermission(); err == nil {
		t.Fatal("CPU video on without consent")
	}
	agentAPI(t, s, "PUT", path, M{"cpu_video": true}, 400)
	r := WithClientLocation(httptest.NewRequest("GET", "/", nil), false, true)
	if _, e := s.developerSettings(r, nil); e != noAccess {
		t.Fatal(e)
	}
	agentAPI(t, s, "PUT", path, M{"cpu_video": true, "confirm_cpu": true}, 200)
	if ok, e := s.videoPermission(); !ok || e != nil {
		t.Fatal(e)
	}
	t.Setenv(cpuVideoEnv, "0")
	s.applyDeveloperOptions(obj(s.get(developerKey, nil)))
	agentAPI(t, s, "PUT", path, M{"cpu_video": true, "confirm_cpu": true}, 400)
	if p := check(); p["cpu_video"] == true || p["cpu_locked"] != true {
		t.Fatal(p)
	}
	t.Setenv(cpuVideoEnv, "")
	t.Setenv(localClaudeEnv, "invalid")
	s.applyDeveloperOptions(obj(s.get(developerKey, nil)))
	if p := check(); p["cpu_video"] != true || p["claude_enabled"] != false || p["claude_locked"] != true {
		t.Fatal(p)
	}
	agentAPI(t, s, "PUT", path, M{"claude_enabled": true}, 400)
}

func TestDeveloperClaude(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	t.Setenv(cpuVideoEnv, "")
	t.Setenv(localClaudeEnv, "")
	bin := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	t.Setenv("ANTHROPIC_API_KEY", "must-not-pass")
	t.Setenv("CLAUDE_CODE_MAX_OUTPUT_TOKENS", "64000")
	s := testService(t)
	const path = "settings/developer"
	probe := func() M { return agentAPI(t, s, "POST", path, M{"action": "check_claude", "confirmed": true}, 200) }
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
	agentAPI(t, s, "GET", path, nil, 200)
	agentAPI(t, s, "POST", path, M{"action": "check_claude"}, 400)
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
	req := M{"model": "claude-sonnet-4-6", "messages": []any{M{"role": "user", "content": "test"}}, "max_tokens": 24}
	res, err := c.accountChat(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	ctx, release := s.agentContext(context.Background(), "claude_code")
	defer release()
	agentAPI(t, s, "PUT", path, M{"claude_enabled": false}, 200)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("active calls not cancelled")
	}
	if _, e := s.providerConnection(t.Context(), stored, ""); e == nil {
		t.Fatal("disabled account")
	}
	if _, e := c.accountChat(t.Context(), req); e == nil {
		t.Fatal("stale connection")
	}
	agentAPI(t, s, "POST", path, M{"action": "check_claude", "confirmed": true}, 400)
}
