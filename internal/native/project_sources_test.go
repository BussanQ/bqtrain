package native

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestWorkspaceProjectSources(t *testing.T) {
	s := testService(t)
	workspaceRequest(t, s, "POST", testProjects, M{"name": "来源", "id": "a"}, 200)
	workspaceRequest(t, s, "POST", testProjects, M{"name": "空", "id": "b"}, 200)
	source := "rag/projects/a/"
	doc := workspaceUpload(t, s, source+"documents", "file", map[string]string{"note.md": "长江大桥"}, nil, 200)
	check := func(id, text string) {
		v := workspaceRequest(t, s, "GET", "rag/documents/"+id+"/file-url", nil, 200)
		resp := workspaceCall(t, s, httptest.NewRequest("GET", str(v, "url"), nil), 200)
		if resp.Body.String() != text {
			t.Fatal(resp.Body)
		}
	}
	check(str(doc, "id"), "长江大桥")
	search := func(id, q string, n int) {
		hits := workspaceRequest(t, s, "POST", "rag/search", M{"project_id": id, "query": q, "mode": "lexical"}, 200)
		if len(list(hits["results"])) != n {
			t.Fatal(q, hits)
		}
	}
	search("a", "长江", 1)
	search("b", "长江", 0)
	dir := t.TempDir()
	file := join(dir, "file.html")
	if e := os.WriteFile(file, []byte("<p>西湖日落</p><script>ignore</script>"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(dir, ".secret.txt"), []byte("hidden"), 0600); e != nil {
		t.Fatal(e)
	}
	os.Symlink(file, join(dir, "other.md"))
	grant, e := s.GrantFolder(dir)
	if e != nil {
		t.Fatal(e)
	}
	link := workspaceRequest(t, s, "POST", source+"linked-folders", M{"nativePathLease": grant, "displayName": "景点", "autoSync": false}, 200)
	if link["documentCount"] != float64(1) || link["status"] != "completed" {
		t.Fatal(link)
	}
	search("a", "西湖", 1)
	search("a", "hidden", 0)
	search("a", "ignore", 0)
	path := "rag/linked-folders/" + str(link, "id")
	docs := list(workspaceRequest(t, s, "GET", source+"documents", nil, 200)["documents"])
	if len(docs) != 2 {
		t.Fatal(docs)
	}
	for _, item := range docs {
		d := obj(item)
		if d["managed"] == true {
			check(str(d, "id"), "<p>西湖日落</p><script>ignore</script>")
			workspaceRequest(t, s, "DELETE", "rag/documents/"+str(d, "id"), nil, 400)
		}
	}
	if e = os.WriteFile(file, []byte("<p>夜色</p>"), 0600); e != nil {
		t.Fatal(e)
	}
	search("a", "西湖", 1)
	workspaceRequest(t, s, "POST", path+"/sync", M{}, 200)
	search("a", "西湖", 0)
	search("a", "夜色", 1)
	workspaceRequest(t, s, "POST", path+"/rebuild", M{}, 200)
	workspaceRequest(t, s, "PATCH", path, M{"autoSync": true}, 200)
	if e = os.WriteFile(file, []byte("<p>杭州</p>"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec("UPDATE bq_project_links SET synced=0"); e != nil {
		t.Fatal(e)
	}
	search("a", "夜色", 0)
	search("a", "杭州", 1)
	ls := workspaceRequest(t, s, "GET", "rag/linked-folders?scope_type=project&scope_id=a", nil, 200)
	if len(list(ls["linkedFolders"])) != 1 {
		t.Fatal(ls)
	}
	workspaceRequest(t, s, "DELETE", path+"?remove_index=true", nil, 200)
	if b, e := os.ReadFile(file); e != nil || !strings.Contains(string(b), "杭州") {
		t.Fatal(e, string(b))
	}
	search("a", "杭州", 0)
	workspaceRequest(t, s, "DELETE", testProjects+"/a", nil, 200)
	for _, table := range []string{"bq_project_sources", "bq_project_links", "bq_documents", "bq_terms", "bq_chunks"} {
		count := 0
		if e = s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); e != nil || count != 0 {
			t.Fatal(table, e, count)
		}
	}
}
