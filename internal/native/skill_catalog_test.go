package native

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSkillSourceScope(t *testing.T) {
	s := testService(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	write := func(dir, name, body string) string {
		dest := join(dir, name)
		if e := os.MkdirAll(dest, 0700); e != nil {
			t.Fatal(e)
		}
		path := join(dest, "SKILL.md")
		if e := os.WriteFile(path, []byte("---\nname: "+name+"\ndescription: metadata\n---\n"+body), 0600); e != nil {
			t.Fatal(e)
		}
		return path
	}
	write(join(home, ".claude/skills"), "fold", "private")
	if _, e := s.activeSkill(s.db, "", "fold"); e == nil {
		t.Fatal("private source implicitly enabled")
	}
	agentAPI(t, s, "PUT", "skills/config/locations", M{"claude": true}, 200)
	doc, e := s.activeSkill(s.db, "", "fold")
	if e != nil || doc["source"] != "claude" || doc["linked"] != true {
		t.Fatal(doc, e)
	}
	req := M{"messages": []any{M{"role": "user", "content": "try @fold。"}}}
	if s.skillInstructions(req) != "" {
		t.Fatal("private content silently attached")
	}
	req["skill_selection"] = M{"fold": doc["digest"]}
	if s.skillInstructions(req) != "private" {
		t.Fatal("reviewed version missing")
	}
	agentAPI(t, s, "POST", "skills", M{"name": "fold", "instructions": "workspace", "description": "demo"}, 200)
	if _, e = s.resolveTurnSkills(req); e == nil {
		t.Fatal("outdated approval accepted")
	}
	delete(req, "skill_selection")
	if s.skillInstructions(req) != "workspace" {
		t.Fatal("workspace not used")
	}
	req["provider_id"] = "external"
	if s.skillInstructions(req) != "" {
		t.Fatal("unreviewed third party")
	}
	delete(req, "provider_id")
	dir := t.TempDir()
	file := write(join(dir, "skills"), "fold", "project")
	lease, e := s.GrantFolder(dir)
	if e != nil {
		t.Fatal(e)
	}
	p := workspaceRequest(t, s, "POST", testProjects, M{"id": "scope", "name": "scope", "nativePathLease": lease}, 200)
	workspaceRequest(
		t,
		s,
		"PATCH",
		testProjects+"/scope",
		M{"folderSkills": true, "folderSkillsFor": p["workingFolder"]},
		200,
	)
	workspaceRequest(
		t,
		s,
		"POST",
		"chat/threads",
		M{"id": "scoped", "projectId": "scope", "modelType": "base", "title": "测试", "createdAt": 1},
		200,
	)
	docs, e := s.skillIndex(s.db, "scope", "fold")
	if e != nil || len(docs) != 3 || docs[0]["source"] != "project" || docs[1]["shadowed"] != true ||
		docs[2]["shadowed"] != true {
		t.Fatal(e, docs)
	}
	req["thread_id"] = "scoped"
	req["skill_selection"] = M{"fold": docs[0]["digest"]}
	if s.skillInstructions(req) != "project" {
		t.Fatal(req)
	}
	agentAPI(t, s, "PUT", "skills/fold/enabled?project_id=scope", M{"enabled": false}, 200)
	if _, e = s.activeSkill(s.db, "scope", "fold"); e == nil {
		t.Fatal("project flag lost")
	}
	if _, e = s.activeSkill(s.db, "", "fold"); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "PUT", "skills?project_id=scope", M{"enabled": nil}, 200)
	if s.skillInstructions(req) != "project" {
		t.Fatal("project default not restored")
	}
	if e = os.WriteFile(file, []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.resolveTurnSkills(req); e == nil {
		t.Fatal("stale linked instructions accepted")
	}
	agentAPI(
		t,
		s,
		"PUT",
		"skills/fold/source",
		M{"content": "---\nname: fold\ndescription: demo\nuser-invocable: false\n---\nprivate"},
		200,
	)
	if s.skillInstructions(M{"messages": req["messages"]}) != "" {
		t.Fatal("non-invocable skill used")
	}
	if got := strings.Join(skillMentions("/a @b @a @b @c, test@example.com abc /ignored"), ","); got != "a,b,c" {
		t.Fatal(got)
	}
}

func TestSkillScheduledGrant(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	calls := make(chan string, 1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		calls <- string(body)
		respond(w, 200, M{"choices": []M{{"message": M{"role": "assistant", "content": "finished"}}}})
	}))
	defer fake.Close()
	s.models = []*server{{id: "tiny", base: fake.URL}}
	s.StartScheduler(func() bool { return true })
	agentAPI(t, s, "POST", "skills", M{"name": "notes", "instructions": "from-skill", "description": "demo"}, 200)
	original := taskAPI(
		t,
		s,
		"POST",
		"",
		M{
			"nativeTools":    true,
			"authorizeTools": true,
			"skills":         []string{"notes"},
			"model":          "tiny",
			"title":          "check",
			"prompt":         "q",
			"enabled":        false,
			"timezone":       "UTC",
			"schedule":       M{"kind": "hourly", "hours": 1},
		},
		201,
	)
	path := "/" + str(original, "id")
	if e := s.validTaskGrant(original); e != nil {
		t.Fatal(original, e)
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 202)
	select {
	case body := <-calls:
		if !strings.Contains(body, "from-skill") || strings.Contains(body, `"tools"`) {
			t.Fatal(body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal(taskAPI(t, s, "GET", path, nil, 200))
	}
	agentAPI(t, s, "PUT", "skills/notes", M{"instructions": "changed", "description": "demo"}, 200)
	if e := s.validTaskGrant(original); e == nil {
		t.Fatal("old task permission still active")
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	wildcard := taskAPI(t, s, "PATCH", path, M{"authorizeTools": true, "skills": "*"}, 200)
	if e := s.validTaskGrant(wildcard); e != nil {
		t.Fatal(e)
	}
	agentAPI(t, s, "PUT", "skills/notes/enabled", M{"enabled": false}, 200)
	if e := s.validTaskGrant(wildcard); e == nil {
		t.Fatal("wildcard grant failed to bind skill set")
	}
}
