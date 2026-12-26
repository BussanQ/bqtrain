package native

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func workspaceRequest(t *testing.T, s *Service, method, path string, m M, want int) M {
	t.Helper()
	var body io.Reader
	if m != nil {
		body = strings.NewReader(encode(m))
	}
	req := httptest.NewRequest(method, "/api/"+path, body)
	if m != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := workspaceCall(t, s, req, want)
	v := M{}
	if e := json.Unmarshal(rec.Body.Bytes(), &v); e != nil {
		t.Fatalf("%s %s: %v %s", method, path, e, rec.Body.String())
	}
	return v
}

func workspaceCall(t *testing.T, s *Service, req *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	if !s.Handle(rec, req, nil, 0) || rec.Code != want {
		t.Fatalf("%s %s: expected %d, got %d %s", req.Method, req.URL, want, rec.Code, rec.Body.String())
	}
	return rec
}

func workspaceUpload(t *testing.T, s *Service, path, field string, files map[string]string, fields map[string]string, want int) M {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for name, value := range files {
		part, e := w.CreateFormFile(field, name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = io.WriteString(part, value); e != nil {
			t.Fatal(e)
		}
	}
	for k, v := range fields {
		if e := w.WriteField(k, v); e != nil {
			t.Fatal(e)
		}
	}
	if e := w.Close(); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/api/"+path, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	rec := workspaceCall(t, s, req, want)
	var v M
	if e := json.Unmarshal(rec.Body.Bytes(), &v); e != nil {
		t.Fatalf("%s %v %s", path, e, rec.Body)
	}
	return v
}

const testProjects = "chat/projects"

func TestWorkspaceProjects(t *testing.T) {
	s := testService(t)
	p := workspaceRequest(t, s, "POST", testProjects, M{"id": "p", "name": " 项目甲 ", "instructions": "提示", "mcpServerIds": []string{"m"}, "memoryMode": "project_only", "rootPath": t.TempDir()}, 200)
	if p["name"] != "项目甲" || p["memoryMode"] != "project_only" || p["archived"] != false || !beneath(s.root, str(p, "rootPath")) {
		t.Fatal(p)
	}
	dir := str(p, "sandboxPath")
	if info, e := os.Stat(dir); e != nil || !info.IsDir() {
		t.Fatal(dir, e)
	}
	project := testProjects + "/p"
	workspaceRequest(t, s, "POST", testProjects, M{"name": "覆盖", "id": "p"}, 409)
	workspaceRequest(t, s, "PATCH", project, M{"memoryMode": "unknown"}, 400)
	patch := workspaceRequest(t, s, "PATCH", project, M{"name": "乙", "archived": true}, 200)
	if patch["instructions"] != "提示" || patch["name"] != "乙" || len(list(patch["mcpServerIds"])) != 1 {
		t.Fatal(patch)
	}
	if len(list(workspaceRequest(t, s, "GET", testProjects, nil, 200)["projects"])) != 0 {
		t.Fatal("archived project visible")
	}
	if len(list(workspaceRequest(t, s, "GET", testProjects+"?include_archived=true", nil, 200)["projects"])) != 1 {
		t.Fatal("archived project missing")
	}
	workspaceRequest(t, s, "PATCH", project, M{"archived": false, "mcpServerIds": nil}, 200)
	workspaceRequest(t, s, "POST", "chat/threads", M{"id": "t", "projectId": "p", "title": "test", "modelType": "base", "createdAt": 1}, 200)
	workspaceRequest(t, s, "DELETE", project, nil, 200)
	if _, e := os.Stat(dir); e != nil {
		t.Fatal(e)
	}
	if len(list(workspaceRequest(t, s, "GET", "chat/threads", nil, 200)["threads"])) != 0 {
		t.Fatal("project deletion left members")
	}
	workspaceRequest(t, s, "GET", project, nil, 404)
}

func TestWorkspaceProjectFiles(t *testing.T) {
	s := testService(t)
	p := workspaceRequest(t, s, "POST", testProjects, M{"id": "p", "name": "文件"}, 200)
	files := testProjects + "/p/files"
	workspaceRequest(t, s, "POST", files, M{"kind": "dir", "path": "文档"}, 200)
	workspaceUpload(t, s, files+"?path="+url.QueryEscape("文档"), "file", map[string]string{"记录.md": "abc"}, nil, 400)
	workspaceUpload(t, s, files+"/upload?path="+url.QueryEscape("文档"), "file", map[string]string{"记录.md": "abc"}, nil, 200)
	workspaceRequest(t, s, "PUT", files+"/content", M{"create": true, "path": "文档/记录.md", "text": "overwrite"}, 409)
	workspaceRequest(t, s, "PUT", files+"/content", M{"create": true, "path": ".hidden", "text": "text"}, 200)
	if len(list(workspaceRequest(t, s, "GET", files, nil, 200)["entries"])) != 1 {
		t.Fatal("hidden file exposed")
	}
	if len(list(workspaceRequest(t, s, "GET", files+"?show_hidden=true", nil, 200)["entries"])) != 2 {
		t.Fatal("hidden file absent")
	}
	v := workspaceRequest(t, s, "GET", files+"/search?q=.md", nil, 200)
	if len(list(v["results"])) != 1 {
		t.Fatal(v)
	}
	match := obj(list(v["results"])[0])
	if match["path"] != "文档/记录.md" || match["size"] != float64(3) {
		t.Fatal(match)
	}
	args := M{"path": match["path"], "fingerprint": match["fingerprint"], "text": "新版内容"}
	workspaceRequest(t, s, "PUT", files+"/content", args, 200)
	workspaceRequest(t, s, "PUT", files+"/content", args, 409)
	reply := workspaceCall(t, s, httptest.NewRequest("GET", "/api/"+files+"/content?path="+url.QueryEscape("文档/记录.md"), nil), 200)
	if reply.Body.String() != "新版内容" {
		t.Fatal(reply.Body)
	}
	outside := join(t.TempDir(), "secret.txt")
	if e := os.WriteFile(outside, []byte("secret"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, join(str(p, "sandboxPath"), "outside")); e == nil {
		workspaceRequest(t, s, "GET", files+"/content?path=outside", nil, 403)
		workspaceRequest(t, s, "PUT", files+"/content", M{"path": "outside", "create": true, "text": "danger"}, 409)
		if v, _ := os.ReadFile(outside); string(v) != "secret" {
			t.Fatal("changed symlink target")
		}
	}
	for _, path := range []string{"../secret", "/etc/passwd", "abc/../secret", "a\\secret", ".git/config"} {
		workspaceRequest(t, s, "GET", files+"/content?path="+url.QueryEscape(path), nil, 403)
	}
	result, e := s.copyToProject("p", "files", "abc.json", strings.NewReader("{}"))
	if e != nil || result["already"] != false {
		t.Fatal(e, result)
	}
	result, e = s.copyToProject("p", "files", "abc.json", strings.NewReader("other"))
	if e != nil || result["already"] != true {
		t.Fatal(e, result)
	}
	if v, e := os.ReadFile(str(result, "path")); e != nil || string(v) != "{}" {
		t.Fatal(e, string(v))
	}
}

func TestWorkspaceFolderGrants(t *testing.T) {
	root := t.TempDir()
	s, e := New(t.Context(), root, studio.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	defer func() { s.Close() }()
	p := workspaceRequest(t, s, "POST", testProjects, M{"name": "测试", "id": "p"}, 200)
	project := testProjects + "/p"
	attach := project + "/working-folder"
	chosen := t.TempDir()
	if _, e = s.GrantFolder(root); e == nil {
		t.Fatal("app folder granted")
	}
	if _, e = s.GrantFolder(join(root, "studio")); e == nil {
		t.Fatal("database folder granted")
	}
	workspaceRequest(t, s, "PUT", attach, M{"serverPath": chosen}, 400)
	lease, e := s.GrantFolder(chosen)
	if e != nil {
		t.Fatal(e)
	}
	g := s.workspace.grants[lease]
	g.expires = time.Now().Add(-time.Second)
	s.workspace.grants[lease] = g
	workspaceRequest(t, s, "PUT", attach, M{"nativePathLease": lease}, 400)
	lease, e = s.GrantFolder(chosen)
	if e != nil {
		t.Fatal(e)
	}
	linked := workspaceRequest(t, s, "PUT", attach, M{"nativePathLease": lease}, 200)
	if linked["workingFolderStatus"] != "ok" {
		t.Fatal(linked)
	}
	workspaceRequest(t, s, "PUT", attach, M{"nativePathLease": lease}, 400)
	workspaceRequest(t, s, "PATCH", project, M{"folderSkills": true, "folderSkillsFor": "elsewhere"}, 409)
	workspaceRequest(t, s, "PATCH", project, M{"folderSkills": true, "folderSkillsFor": linked["workingFolder"]}, 200)
	s.Close()
	s, e = New(t.Context(), root, studio.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "PUT", project+"/files/content", M{"path": "note", "text": "ok", "create": true}, 200)
	if b, e := os.ReadFile(join(chosen, "note")); e != nil || string(b) != "ok" {
		t.Fatal(e)
	}
	if e = os.Rename(chosen, chosen+"-old"); e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(chosen + "-old")
	if e = os.Mkdir(chosen, 0700); e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "GET", project+"/files", nil, 400)
	unlinked := workspaceRequest(t, s, "DELETE", attach, nil, 200)
	if unlinked["folderSkills"] != false || unlinked["workingFolder"] != nil {
		t.Fatal(unlinked)
	}
	lease, e = s.GrantFolder(chosen)
	if e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "PUT", attach, M{"nativePathLease": lease}, 200)
	workspaceRequest(t, s, "DELETE", project+"?delete_files=true", nil, 200)
	if _, e = os.Stat(str(p, "rootPath")); !os.IsNotExist(e) {
		t.Fatal("managed project root not deleted", e)
	}
	if _, e = os.Stat(chosen); e != nil {
		t.Fatal("linked directory removed")
	}
}

func TestWorkspaceOwnerAndLegacyProjects(t *testing.T) {
	s := testService(t)
	s.OwnerActive = func() bool { return false }
	workspaceRequest(t, s, "GET", testProjects, nil, 403)
	workspaceRequest(t, s, "POST", testProjects, M{"name": "禁止"}, 403)
	workspaceRequest(t, s, "GET", "library", nil, 403)
	if _, e := s.GrantFolder(t.TempDir()); e == nil {
		t.Fatal("非属主获得目录授权")
	}
	s.OwnerActive = func() bool { return true }
	if _, e := s.GrantFolder(s.root); e == nil {
		t.Fatal("允许直接关联内部目录")
	}
	if _, e := s.GrantFolder(join(s.root, "studio")); e == nil {
		t.Fatal("允许关联数据库目录")
	}
	if _, e := s.db.Exec("INSERT INTO chat_projects(id,name,created_at,updated_at) VALUES('old','旧项目',1,1)"); e != nil {
		t.Fatal(e)
	}
	p := testProjects + "/old"
	initial := workspaceRequest(t, s, "GET", p+"?require_workspace=false", nil, 200)
	if initial["rootPath"] != nil {
		t.Fatal(initial)
	}
	created := workspaceRequest(t, s, "GET", p, nil, 200)
	if created["canDeleteFiles"] != true {
		t.Fatal(created)
	}
	workspaceRequest(t, s, "PUT", p+"/files/content", M{"path": "AGENTS.md", "text": "项目说明", "create": true}, 200)
	if got := workspaceRequest(t, s, "GET", "chat/agents-md?project_id=old", nil, 200); got["text"] != "项目说明" {
		t.Fatal(got)
	}
	if got := workspaceRequest(t, s, "GET", "chat/project-folder-access", nil, 200); got["serverPath"] != false {
		t.Fatal(got)
	}
	if got := workspaceRequest(t, s, "GET", p+"/changes", nil, 200); got["repo"] != false {
		t.Fatal(got)
	}
	workspaceRequest(t, s, "PATCH", p, M{"archived": true}, 200)
	workspaceRequest(t, s, "PUT", p+"/files/content", M{"path": "new", "text": "禁止", "create": true}, 400)
	entry := libraryItemFor(t, workspaceRequest(t, s, "GET", "library", nil, 200), "sandbox")
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": entry["id"], "fingerprint": entry["fingerprint"]}, 400)
	workspaceRequest(t, s, "PATCH", p, M{"archived": false}, 200)
	root := str(created, "rootPath")
	if e := os.Rename(root, root+".old"); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(join(root, "sandbox"), 0700); e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "DELETE", p+"?delete_files=true", nil, 409)
	workspaceRequest(t, s, "GET", p+"/files", nil, 409)
	workspaceRequest(t, s, "DELETE", p, nil, 200)
	if _, e := os.Stat(join(root+".old", "sandbox", "AGENTS.md")); e != nil {
		t.Fatal(e)
	}
}

func TestWorkspaceRoutingWithStudio(t *testing.T) {
	s := testService(t)
	workspaceRequest(t, s, "POST", testProjects, M{"id": "a", "name": "项目"}, 200)
	workspaceRequest(t, s, "POST", testProjects, M{"id": "b", "name": "其他项目"}, 200)
	workspaceRequest(t, s, "POST", "chat/threads", M{"id": "thread", "projectId": "a", "modelType": "base", "title": "示例", "createdAt": 1}, 200)
	workspaceRequest(t, s, "POST", "rag/search", M{"thread_id": "thread", "project_id": "b", "query": "跨项目"}, 400)
	workspaceRequest(t, s, "POST", "rag/search", M{"thread_id": "thread", "project_id": "a", "query": "本项目"}, 200)
	for _, tc := range []struct {
		path  string
		local bool
	}{
		{"chat/projects", true}, {"chat/projects/a/files", true}, {"library", true},
		{"rag/projects/a/documents", true}, {"rag/threads/thread/documents", true},
		{"rag/linked-folders?scope_type=project&scope_id=a", true}, {"rag/knowledge-bases", false},
		{"rag/threads/other/documents", false},
	} {
		req := httptest.NewRequest("GET", "/api/"+tc.path, nil)
		req.Header.Set("X-BQ-Studio", "1")
		rec := httptest.NewRecorder()
		if got := s.Handle(rec, req, &studio.Client{}, 0); got != tc.local || got && rec.Code != 200 {
			t.Fatalf("%s got native=%v %d %s", tc.path, got, rec.Code, rec.Body)
		}
	}
}
