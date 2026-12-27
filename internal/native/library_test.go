package native

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func libraryItemFor(t *testing.T, items M, source string) M {
	t.Helper()
	for _, item := range list(items["items"]) {
		if obj(item)["source"] == source {
			return obj(item)
		}
	}
	t.Fatalf("no %q in %v", source, items)
	return nil
}

func TestWorkspaceLibrary(t *testing.T) {
	s := testService(t)
	folder := workspaceRequest(t, s, "POST", "library/folders", M{"name": "根"}, 200)
	child := workspaceRequest(t, s, "POST", "library/folders", M{"name": "内", "parentId": folder["id"]}, 200)
	workspaceRequest(t, s, "PATCH", "library/folders/"+str(folder, "id"), M{"parentId": child["id"]}, 400)
	workspaceUpload(t, s, "library/uploads", "files", map[string]string{"note.md": "abc"}, map[string]string{"folderId": "bad"}, 404)
	entries, e := os.ReadDir(s.workspaceLocation("uploads"))
	if e != nil || len(entries) != 0 {
		t.Fatal("failed upload left files", e, entries)
	}
	out := workspaceUpload(t, s, "library/uploads", "files", map[string]string{"note.md": "abc", "demo.txt": "hello"}, map[string]string{"folderId": str(child, "id")}, 200)
	if len(list(out["ids"])) != 2 {
		t.Fatal(out)
	}
	items := workspaceRequest(t, s, "GET", "library", nil, 200)
	if len(list(items["items"])) != 2 || len(list(items["folders"])) != 2 {
		t.Fatal(items)
	}
	v := obj(list(items["items"])[0])
	if v["folderId"] != child["id"] || v["favorite"] != false {
		t.Fatal(v)
	}
	id := str(v, "id")
	path := "library/items/download?id=" + url.QueryEscape(id)
	old := workspaceCall(t, s, httptest.NewRequest("GET", "/api/"+path, nil), 200).Body.String()
	if old != "abc" && old != "hello" {
		t.Fatal(old)
	}
	if e := os.WriteFile(join(s.workspaceLocation("uploads"), "private-file"), []byte("private"), 0600); e != nil {
		t.Fatal(e)
	}
	workspaceRequest(t, s, "GET", "library/items/download?id=upload:private-file", nil, 404)
	workspaceRequest(t, s, "PATCH", "library/items", M{"id": id, "name": "显示名", "favorite": true}, 200)
	workspaceRequest(t, s, "POST", "library/items/opened", M{"id": id}, 200)
	if favorites := list(workspaceRequest(t, s, "GET", "library/favorites", nil, 200)["ids"]); len(favorites) != 1 || favorites[0] != id {
		t.Fatal(favorites)
	}
	workspaceRequest(t, s, "DELETE", "library/folders/"+str(child, "id"), nil, 200)
	items = workspaceRequest(t, s, "GET", "library/items", nil, 200)
	for _, row := range list(items["items"]) {
		value := obj(row)
		if value["folderId"] != folder["id"] {
			t.Fatal(value)
		}
		if value["id"] == id && (value["favorite"] != true || value["name"] != "显示名" || value["openedAt"] == nil) {
			t.Fatal(value)
		}
	}
	edit := "library/uploads/" + strings.TrimPrefix(id, "upload:") + "/text"
	saved := workspaceRequest(t, s, "PUT", edit, M{"text": "hello world", "fingerprint": v["fingerprint"]}, 200)
	workspaceRequest(t, s, "PUT", edit, M{"text": "clobber", "fingerprint": v["fingerprint"]}, 409)
	req := httptest.NewRequest("GET", "/api/"+path, nil)
	req.Header.Set("Range", "bytes=1-4")
	if rec := workspaceCall(t, s, req, 206); rec.Body.String() != "ello" || rec.Header().Get("Content-Range") != "bytes 1-4/11" {
		t.Fatal(rec.Body, rec.Header())
	}
	p := workspaceRequest(t, s, "POST", testProjects, M{"name": "工作区", "id": "p"}, 200)
	cp := workspaceRequest(t, s, "POST", "library/items/project", M{"id": id, "projectId": p["id"]}, 200)
	if !beneath(str(p, "sandboxPath"), str(cp, "path")) {
		t.Fatal(cp)
	}
	again := workspaceRequest(t, s, "POST", "library/items/project", M{"id": id, "projectId": p["id"]}, 200)
	if again["already"] != true {
		t.Fatal(again)
	}
	copy := libraryItemFor(t, workspaceRequest(t, s, "GET", "library", nil, 200), "sandbox")
	if copy["projectId"] != "p" {
		t.Fatal(copy)
	}
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": copy["id"]}, 409)
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": copy["id"], "fingerprint": copy["fingerprint"]}, 200)
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": id, "fingerprint": saved["fingerprint"]}, 200)
	workspaceRequest(t, s, "GET", path, nil, 404)
	if files, e := os.ReadDir(s.workspaceLocation("uploads")); e != nil || len(files) != 2 {
		t.Fatal(files, e)
	}
}

func TestWorkspaceLibraryCollections(t *testing.T) {
	s := testService(t)
	workspaceRequest(t, s, "POST", "chat/threads", M{"id": "chat", "modelType": "base", "title": "示例", "createdAt": 1}, 200)
	attachments := []M{{"id": "clip:one", "name": "记录.md", "contentType": "text/markdown", "content": []M{{"type": "text", "text": "<pasted_text name=\"记录.md\">\n保留此行\n</pasted_text>"}}}}
	if e := putMessage(s.db, M{"id": "msg:001", "threadId": "chat", "createdAt": 2, "role": "user", "content": []M{}, "attachments": attachments}); e != nil {
		t.Fatal(e)
	}
	img := image.NewRGBA(image.Rect(0, 0, 24, 24))
	img.Set(5, 5, color.White)
	var raw bytes.Buffer
	if e := png.Encode(&raw, img); e != nil {
		t.Fatal(e)
	}
	media, e := s.saveMedia(t.Context(), "image", M{"prompt": "湖", "width": 24, "height": 24, "steps": 4, "guidance": 1.0, "seed": 42}, bytes.NewReader(raw.Bytes()))
	if e != nil {
		t.Fatal(e)
	}
	if e = os.MkdirAll(join(s.root, "workspace/outputs/test"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(join(s.root, "workspace/outputs/test/weights.safetensors"), []byte("train"), 0600); e != nil {
		t.Fatal(e)
	}
	items := workspaceRequest(t, s, "GET", "library", nil, 200)
	image := libraryItemFor(t, items, "image")
	if image["name"] != "湖" || image["id"] != "image:"+str(media, "id") {
		t.Fatal(image)
	}
	thumb := workspaceCall(t, s, httptest.NewRequest("GET", "/api/library/items/thumbnail?id="+str(image, "id"), nil), 200)
	if thumb.Header().Get("Content-Type") != "image/jpeg" || !bytes.HasPrefix(thumb.Body.Bytes(), []byte{0xff, 0xd8}) {
		t.Fatal(thumb.Header())
	}
	attachment := libraryItemFor(t, items, "attachment")
	if attachment["threadId"] != "chat" {
		t.Fatal(attachment)
	}
	for _, tc := range []struct {
		row  M
		text string
	}{{attachment, "保留此行"}, {libraryItemFor(t, items, "training"), "train"}} {
		rec := workspaceCall(t, s, httptest.NewRequest("GET", "/api/library/items/download?id="+url.QueryEscape(str(tc.row, "id")), nil), 200)
		if rec.Body.String() != tc.text {
			t.Fatal(rec.Body.String())
		}
	}
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": image["id"]}, 200)
	workspaceRequest(t, s, "POST", "library/items/delete", M{"id": attachment["id"]}, 200)
	if _, e = s.mediaRecord("image", str(media, "id")); e == nil {
		t.Fatal("deleted media is still present")
	}
	var stored string
	if e = s.db.QueryRow("SELECT attachments_json FROM chat_messages WHERE id='msg:001'").Scan(&stored); e != nil || stored != "[]" {
		t.Fatal(e, stored)
	}
	workspaceRequest(t, s, "GET", "library/items/download?id=model:training:"+url.QueryEscape(join(s.root, "workspace/bqtrain.db")), nil, 403)
}

func TestWorkspaceLibraryLocation(t *testing.T) {
	s := testService(t)
	out := workspaceUpload(t, s, "library/uploads", "files", map[string]string{"note.txt": "notes"}, nil, 200)
	id := list(out["ids"])[0].(string)
	dir := t.TempDir()
	defaultPath := s.workspaceLocation("uploads")
	target := filepath.Join(dir, librarySubdir["uploads"])
	if e := os.Mkdir(target, 0700); e != nil {
		t.Fatal(e)
	}
	keep := join(target, "existing")
	if e := os.WriteFile(keep, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	move := func(status int) M {
		grant, e := s.GrantFolder(dir)
		if e != nil {
			t.Fatal(e)
		}
		return workspaceRequest(t, s, "POST", "library/locations/move", M{"nativePathLease": grant, "key": "uploads"}, status)
	}
	workspaceRequest(t, s, "POST", "library/locations/move", M{"path": dir, "key": "uploads"}, 400)
	move(400)
	if b, e := os.ReadFile(keep); e != nil || string(b) != "keep" {
		t.Fatal(e, b)
	}
	if e := os.Remove(keep); e != nil {
		t.Fatal(e)
	}
	move(200)
	if name := s.workspaceLocation("uploads"); name == defaultPath || filepath.Base(name) != librarySubdir["uploads"] {
		t.Fatal(name)
	}
	if entries, e := os.ReadDir(defaultPath); e != nil || len(entries) != 0 {
		t.Fatal(e, entries)
	}
	assertData := func() {
		rec := workspaceCall(t, s, httptest.NewRequest("GET", "/api/library/items/download?id="+id, nil), 200)
		if rec.Body.String() != "notes" {
			t.Fatal(rec.Body.String())
		}
	}
	assertData()
	workspaceRequest(t, s, "POST", "library/locations/move", M{"path": nil, "key": "uploads"}, 200)
	assertData()
	if s.workspaceLocation("uploads") != defaultPath {
		t.Fatal("wrong reset location")
	}
}

func TestWorkspaceLibraryTextEncoding(t *testing.T) {
	s := testService(t)
	for _, tc := range []struct{ encoding, initial, result string }{
		{"utf-16le", "\xff\xfeA\x00", "\xff\xfe\x2d\x4e"},
		{"utf-16be", "\xfe\xff\x00A", "\xfe\xff\x4e\x2d"},
	} {
		out := workspaceUpload(t, s, "library/uploads", "files", map[string]string{"note.txt": tc.initial}, nil, 200)
		id := list(out["ids"])[0].(string)
		edit := "library/uploads/" + strings.TrimPrefix(id, "upload:") + "/text"
		workspaceRequest(t, s, "PUT", edit, M{"text": "中", "encoding": "utf-8"}, 400)
		workspaceRequest(t, s, "PUT", edit, M{"text": "中", "encoding": tc.encoding}, 200)
		rec := workspaceCall(t, s, httptest.NewRequest("GET", "/api/library/items/download?id="+id, nil), 200)
		if rec.Body.String() != tc.result {
			t.Fatalf("%s got %x", tc.encoding, rec.Body.Bytes())
		}
	}
}
