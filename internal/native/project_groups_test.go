package native

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectGroupingAndArchive(t *testing.T) {
	s := testService(t)
	api := func(method, path string, payload M) M {
		t.Helper()
		return workspaceRequest(t, s, method, "chat/"+path, payload, 200)
	}
	parent := api("POST", "project-folders", M{"name": "root"})
	child := api("POST", "project-folders", M{"name": "nested", "parentId": parent["id"]})
	workspaceRequest(
		t,
		s,
		"PATCH",
		"chat/project-folders",
		M{"id": parent["id"], "version": parent["version"], "parentId": child["id"]},
		400,
	)
	workspaceRequest(
		t,
		s,
		"PATCH",
		"chat/project-folders",
		M{"id": parent["id"], "version": "stale", "name": "unexpected"},
		400,
	)
	entry := api("POST", "projects", M{"id": "alpha", "name": "Group demo", "folderId": child["id"]})
	if entry["folderId"] != child["id"] {
		t.Fatal(entry)
	}
	api("PUT", "projects/alpha/placement", M{"pinned": true})
	api("DELETE", "project-folders", child)
	item := api("GET", "projects/alpha", nil)
	if item["pinned"] != true || item["folderId"] != parent["id"] || item["rootPath"] != entry["rootPath"] {
		t.Fatal(item)
	}
	workspaceRequest(t, s, "PUT", "chat/projects/alpha/placement", M{"folderId": "gone"}, 400)
	first := api("GET", "projects/alpha", nil)
	if first["folderId"] != parent["id"] {
		t.Fatal("move had side effects")
	}
	api(
		"POST",
		"threads",
		M{"id": "t", "title": "../my conversation", "projectId": "alpha", "createdAt": 1, "modelType": "base"},
	)
	api("POST", "threads", M{"id": "other", "title": "outside", "createdAt": 1, "modelType": "base"})
	api("PUT", "threads/t/read", M{"unread": true})
	if obj(list(api("GET", "threads?pair_id=", nil)["threads"])[0])["unread"] != true {
		t.Fatal("unread state")
	}
	api("PUT", "threads/t/read", M{})
	data := api("GET", "export?scope=project&id=alpha&archived=all", nil)
	if len(list(data["threads"])) != 1 || len(list(data["projects"])) != 1 ||
		strings.Contains(encode(data), str(entry, "rootPath")) ||
		strings.Contains(encode(data), "outside") {
		t.Fatal(data)
	}
	out := workspaceCall(t, s, httptest.NewRequest("GET", "/api/chat/export?scope=projects&format=zip", nil), 200)
	z, e := zip.NewReader(bytes.NewReader(out.Body.Bytes()), int64(out.Body.Len()))
	if e != nil || len(z.File) != 1 || strings.Contains(z.File[0].Name, "/") {
		t.Fatal(e)
	}
	f, e := z.File[0].Open()
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	var record M
	if json.NewDecoder(f).Decode(&record) != nil || len(list(record["threads"])) != 1 {
		t.Fatal(record)
	}
}
