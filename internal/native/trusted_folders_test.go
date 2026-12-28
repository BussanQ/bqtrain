package native

import (
	"context"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTrustedFolderScope(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	thread := queueThread(t, s)
	root := t.TempDir()
	dir := join(root, "scripts")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	body := []byte("print('from-test-folder')")
	if e := os.WriteFile(join(dir, "a.py"), body, 0600); e != nil {
		t.Fatal(e)
	}
	const endpoint = "settings/sandbox/trusted"
	grant, e := s.GrantFolder(dir)
	if e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "POST", endpoint, M{"confirmed": true, "path": dir}, 400)
	agentAPI(t, s, "POST", endpoint, M{"lease": grant}, 400)
	result := agentAPI(t, s, "POST", endpoint, M{"confirmed": true, "lease": grant}, 200)
	agentAPI(t, s, "POST", endpoint, M{"confirmed": true, "lease": grant}, 400)
	items := list(result["folders"])
	if len(items) != 1 || obj(items[0])["available"] != true || strings.Contains(encode(items), "identity") {
		t.Fatal(result)
	}
	key := str(obj(items[0]), "id")
	remote := WithClientLocation(httptest.NewRequest("GET", "/api/"+endpoint, nil), false, true)
	workspaceCall(t, s, remote, 400)
	payload := M{
		"enabled_tools":  []any{"trusted_read", "trusted_list", "trusted_write", "trusted_run"},
		"sandbox_level":  "high",
		"thread_id":      thread,
		"session_id":     thread,
		"trusted_folder": key,
	}
	if _, e := desktopTools(s.db, payload, true); e == nil {
		t.Fatal("background access")
	}
	payload["provider_id"] = "cloud"
	if _, e := desktopTools(s.db, payload, false); e == nil {
		t.Fatal("provider access")
	}
	delete(payload, "provider_id")
	tools, e := desktopTools(s.db, payload, false)
	if e != nil || !tools["trusted_read"].allow || !tools["trusted_run"].allow || tools["trusted_write"].allow {
		t.Fatal(tools, e)
	}
	invoked := 0
	fake := func(_ context.Context, spec toolSpec, args M, _ int) (string, []M, error) {
		invoked++
		if spec.remote != thread || spec.source != "scratch" || spec.name != "python" || args["code"] != string(body) ||
			len(args) != 1 {
			t.Fatal(spec, args)
		}
		return "ok", nil, nil
	}
	check := func(op string, args M, ok bool) string {
		t.Helper()
		answer, _, e := s.invokeTrusted(t.Context(), tools["trusted_"+op], args, 2048, fake)
		if (e == nil) != ok {
			t.Fatal(op, args, e)
		}
		return answer
	}
	if text := check("list", M{"path": "."}, true); !strings.Contains(text, "a.py") {
		t.Fatal(text)
	}
	rev := scratchDigest(body)
	if text := check("read", M{"path": "a.py"}, true); !strings.Contains(text, rev) {
		t.Fatal(text)
	}
	check("run", M{"path": "a.py", "revision": rev}, true)
	if invoked != 1 {
		t.Fatal("not invoked")
	}
	check("run", M{"path": "a.py", "revision": rev, "command": "do something else"}, false)
	check("write", M{"path": "a.py", "revision": "stale", "content": "moved"}, false)
	check("write", M{"path": "a.py", "revision": rev, "content": "changed"}, true)
	check("run", M{"path": "a.py", "revision": rev}, false)
	check("write", M{"path": ".git/config", "revision": "", "content": "ignored"}, false)
	check("read", M{"path": "../outside"}, false)
	if e = os.Symlink("a.py", join(dir, "linked.py")); e == nil {
		check("read", M{"path": "linked.py"}, false)
	}
	if _, _, e = s.invokeTrusted(remote.Context(), tools["trusted_read"], M{"path": "a.py"}, 2048, fake); e == nil {
		t.Fatal("remote")
	}
	if e = os.Rename(dir, join(root, "archived")); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	check("list", M{"path": "."}, false)
	if current := obj(list(agentAPI(t, s, "GET", endpoint, nil, 200)["folders"])[0]); current["available"] != false {
		t.Fatal(current)
	}
	if e = os.Remove(dir); e != nil {
		t.Fatal(e)
	}
	if e = os.Rename(join(root, "archived"), dir); e != nil {
		t.Fatal(e)
	}
	active, done := s.agentContext(t.Context(), "trusted:"+key)
	defer done()
	agentAPI(t, s, "DELETE", endpoint, M{"id": key}, 200)
	if active.Err() == nil {
		t.Fatal("stale authorization")
	}
	check("read", M{"path": "a.py"}, false)
	if _, e := desktopTools(s.db, payload, false); e == nil {
		t.Fatal("removed folder")
	}
	if invoked != 1 {
		t.Fatal("changed code invoked")
	}
}
