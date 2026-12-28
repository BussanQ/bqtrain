package native

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"
)

func TestGoFolderBrowser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	for _, d := range []string{"Alpha", "beta", ".hidden"} {
		if e := os.Mkdir(join(home, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, f := range []string{"Alpha/model.safetensors", "m.gguf", "m.pt", "other.txt"} {
		if e := os.WriteFile(join(home, f), []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	const route = "models/browse-folders"
	get := func(query string) M { return agentAPI(t, s, "GET", route+"?"+query, nil, 200) }
	at := func(v M, key, field string, str string) M {
		for _, entry := range list(v[key]) {
			if obj(entry)[field] == str {
				return obj(entry)
			}
		}
		return nil
	}
	v := get("model_hints=true")
	if v["current"] != home || num(v, "model_files_here") != 2 ||
		at(v, "entries", "name", "Alpha")["has_models"] != true ||
		at(v, "entries", "name", ".hidden") != nil {
		t.Fatal(v)
	}
	if u := get("show_hidden=true"); at(u, "entries", "name", ".hidden")["hidden"] != true ||
		at(u, "entries", "name", "Alpha")["has_models"] == true {
		t.Fatal(u)
	}
	for _, name := range []string{"", ".", "..", "a/b", "a\\b", ":foo", "bad."} {
		agentAPI(t, s, "POST", route, M{"parent": home, "name": name}, 400)
	}
	path := join(home, "中文 空格")
	add := agentAPI(t, s, "POST", route, M{"name": "中文 空格", "parent": home}, 200)
	if add["current"] != path || at(add, "places", "kind", "recent") != nil {
		t.Fatal(add)
	}
	for range 2 {
		agentAPI(t, s, "POST", route, M{"action": "select", "path": path}, 200)
	}
	v = get("")
	if at(v, "places", "kind", "recent")["path"] != path {
		t.Fatal(v)
	}
	if len(list(s.get(folderHistoryKey, nil))) != 1 {
		t.Fatal("duplicate selection")
	}
	agentAPI(t, s, "POST", route, M{"action": "clear"}, 200)
	if at(get(""), "places", "kind", "recent") != nil {
		t.Fatal("recent list not cleared")
	}
	if runtime.GOOS != "windows" {
		link := join(home, "link")
		if e := os.Symlink(t.TempDir(), link); e != nil {
			t.Fatal(e)
		}
		agentAPI(t, s, "POST", route, M{"parent": link, "name": "unsafe"}, 400)
	}
	r := httptest.NewRequest("GET", "/", nil)
	if _, e := s.browseFolders(r.WithContext(context.WithValue(r.Context(), limitedRemoteKey{}, true)), nil); e != noAccess {
		t.Fatal(e)
	}
	for i := 0; i < folderLimit; i++ {
		if err := os.Mkdir(join(home, fmt.Sprintf("z%03d", i)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if v := get(""); v["truncated"] != true || len(list(v["entries"])) != folderLimit {
		t.Fatal("result limit")
	}
}
