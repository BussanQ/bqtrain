package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

func testApp(t *testing.T, root string) *Workbench {
	t.Helper()
	t.Setenv("BQTRAIN_PYTHON", "")
	app, err := Open(
		context.Background(),
		root,
		hostenv.Config{},
		fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("workbench")}},
		nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	app.Start()
	return app
}

type browserClient struct {
	*testing.T
	*http.Client
	url string
}

func client(t *testing.T, url string) browserClient {
	jar, _ := cookiejar.New(nil)
	return browserClient{t, &http.Client{Jar: jar}, url}
}
func (c browserClient) request(method, path string, data any, status int) M {
	c.Helper()
	b, _ := json.Marshal(data)
	req, _ := http.NewRequest(method, c.url+path, bytes.NewReader(b))
	if data == nil {
		req.Body = http.NoBody
		req.ContentLength = 0
	}
	req.Header.Set("Origin", c.url)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		c.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != status {
		c.Fatalf("%s %s want %d got %d: %s", method, path, status, resp.StatusCode, raw)
	}
	var out M
	json.Unmarshal(raw, &out)
	return out
}
func (c browserClient) setup(login M) {
	c.Helper()
	c.request(
		"POST",
		"/api/session/setup",
		M{"alias": login["alias"], "code": login["code"], "password": "member password"},
		200,
	)
}

func TestWebAccountBoundary(t *testing.T) {
	root := t.TempDir()
	b := testApp(t, root)
	if other, err := Open(t.Context(), root, hostenv.Config{}, nil, nil); err == nil {
		other.Close()
		t.Fatal("duplicate workspace open")
	}
	addr, e := b.Listen(Options{Listen: "127.0.0.1:0"})
	if e != nil {
		t.Fatal(e)
	}
	owner := client(t, addr)
	owner.request("GET", "/chat", nil, 200)
	owner.request("GET", "/api/session", nil, 401)
	owner.request("GET", "/api/auth/accounts", nil, 401)
	setup, e := b.Owner.IssueSetup(native.OwnerID, "Admin")
	if e != nil {
		t.Fatal(e)
	}
	owner.setup(setup)
	if owner.request("GET", "/api/session", nil, 200)["desktop"] != false {
		t.Fatal("desktop capability leaked")
	}
	member := owner.request("POST", "/api/auth/accounts", M{"name": "Test", "models": []string{"only-this"}}, 200)
	id := member["id"].(string)
	setup = owner.request("POST", "/api/access/setup", M{"id": id, "alias": "user1"}, 200)
	second := client(t, addr)
	second.setup(setup)
	anon := client(t, addr)
	anon.request(
		"POST",
		"/api/session/setup",
		M{"alias": "user1", "password": "another password", "code": setup["code"]},
		401,
	)
	anon.request("POST", "/api/session/login", M{"alias": "user1", "password": "wrong password"}, 401)
	for _, path := range []string{"/api/access/logins", "/api/auth/api-keys", "/api/access/web", "/api/llama/status", "/api/inference/load", "/api/chat/projects/any/git", "/api/models/config/local", "/api/train/start", "/api/auth/accounts"} {
		second.request("GET", path, nil, 403)
	}
	second.request(
		"POST",
		"/api/providers/",
		M{"provider_type": "custom", "display_name": "local", "base_url": "http://localhost:9999"},
		400,
	)
	second.request(
		"POST",
		"/api/inference/chat/completions",
		M{"model": "unauthorized", "messages": []M{{"role": "user", "content": "hi"}}},
		400,
	)
	for i, c := range []browserClient{owner, second} {
		name := []string{"first", "second"}[i]
		c.request(
			"POST",
			"/api/chat/threads",
			M{"id": "same", "title": name, "modelType": "local", "createdAt": 1, "updatedAt": 1},
			200,
		)
		c.request("POST", "/api/chat/projects", M{"id": "same", "name": name}, 200)
		c.request("GET", "/api/scheduled-tasks", nil, 200)
		c.request("GET", "/api/train/runs", nil, 200)
	}
	for i, c := range []browserClient{owner, second} {
		name := []string{"first", "second"}[i]
		for _, kind := range []string{"threads", "projects"} {
			entries := c.request("GET", "/api/chat/"+kind, nil, 200)[kind].([]any)
			if len(entries) != 1 || !strings.Contains(string(mustJSON(entries)), name) {
				t.Fatalf("account leak %v", entries)
			}
		}
	}
	if _, e = os.Stat(filepath.Join(root, "accounts", id, "workspace", "bqtrain.db")); e != nil {
		t.Fatal(e)
	}
	private := second.request("POST", "/api/auth/member-keys", M{"name": "test", "access": "inference"}, 200)
	second.request("POST", "/api/auth/member-keys", M{"name": "full", "access": "full", "confirm_full": true}, 400)
	hostKey := owner.request("POST", "/api/auth/api-keys", M{"name": "owner", "access": "inference"}, 200)
	if items := second.request("GET", "/api/auth/member-keys", nil, 200)["api_keys"].([]any); len(items) != 1 {
		t.Fatal(items)
	}
	second.request("DELETE", "/api/auth/member-keys/"+fmt.Sprint(hostKey["id"]), nil, 400)
	second.request(
		"PATCH",
		"/api/auth/member-keys/"+fmt.Sprint(hostKey["id"]),
		M{"name": "oops", "access": "inference"},
		400,
	)
	checkKey := func(status int) {
		req, _ := http.NewRequest("GET", addr+"/v1/models", nil)
		req.Header.Set("Authorization", "Bearer "+private["key"].(string))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatal(resp.StatusCode)
		}
	}
	checkKey(200)
	anon.request("POST", "/api/session/login", M{"alias": "User1", "password": "member password"}, 200)
	second.request(
		"POST",
		"/api/session/password",
		M{"alias": "renamed", "current": "member password", "password": "new member password"},
		200,
	)
	anon.request("GET", "/api/session", nil, 401)
	second.request("GET", "/api/session", nil, 200)
	owner.request("PATCH", "/api/auth/accounts/"+id, M{"active": false}, 200)
	checkKey(401)
	second.request("GET", "/api/session", nil, 401)
	owner.request("PATCH", "/api/auth/accounts/"+id, M{"active": true}, 200)
	second.request("GET", "/api/session", nil, 401)
	second.request("POST", "/api/session/login", M{"alias": "renamed", "password": "new member password"}, 200)
	second.request("POST", "/api/session/logout", M{}, 200)
	second.request("GET", "/api/session", nil, 401)
	b.Close()
	next := testApp(t, root)
	if _, e = next.Owner.SignIn("admin", "member password", ""); e != nil {
		t.Fatal(e)
	}
	if next.members[id] == nil {
		t.Fatal("已启用成员的定时任务没有恢复")
	}
	addr, e = next.Listen(Options{Listen: "127.0.0.1:0"})
	if e != nil {
		t.Fatal(e)
	}
	host := client(t, addr)
	host.request("POST", "/api/session/login", M{"alias": "admin", "password": "member password"}, 200)
	host.request("DELETE", "/api/auth/accounts/"+id, nil, 200)
	checkKey(401)
	archives, err := filepath.Glob(filepath.Join(root, "accounts", ".retired-*-"+id, "workspace", "bqtrain.db"))
	if err != nil || len(archives) != 1 {
		t.Fatalf("missing archive %v %v", archives, err)
	}
	if _, err = os.Stat(filepath.Join(root, "accounts", id)); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if host.request("POST", "/api/auth/accounts", M{"name": "Test"}, 200)["id"] == id {
		t.Fatal("复用了退役工作区")
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestWebHostAndOrigin(t *testing.T) {
	b := testApp(t, t.TempDir())
	for _, opt := range []Options{
		{Listen: "0.0.0.0:7081"}, {Listen: "8.8.8.8:80"}, {Listen: "localhost:8090"}, {Listen: "127.0.0.1:80", PublicURL: "http://example.org"},
	} {
		if _, e := opt.validate(); e == nil {
			t.Fatalf("unsafe address: %#v", opt)
		}
	}
	addr, e := b.Listen(Options{Listen: "127.0.0.1:0"})
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range []string{"host", "origin", "missing", "same-site"} {
		r, _ := http.NewRequest("POST", addr+"/api/session/login", strings.NewReader("{}"))
		switch change {
		case "host":
			r.Host = "example.org"
			r.Header.Set("Origin", "http://example.org")
		case "origin":
			r.Header.Set("Origin", "https://example.org")
		case "same-site":
			r.Header.Set("Origin", addr)
			r.Header.Set("Sec-Fetch-Site", "same-site")
		}
		resp, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Fatalf("accepted %s", change)
		}
	}
	for _, path := range []string{"/api/session", "/api/capabilities", "/api/access/web"} {
		w := httptest.NewRecorder()
		b.Desktop(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatal(path, w.Body.String())
		}
	}
}
