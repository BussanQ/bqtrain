package native

import "testing"

func TestShortcutClients(t *testing.T) {
	s := testService(t)
	for _, platform := range []string{"desktop-mac", "desktop", "web-mac", "web"} {
		path := "settings/shortcuts?client=" + platform
		data := agentAPI(t, s, "GET", path, nil, 200)
		if len(list(data["commands"])) < 69 || data["revision"] != "" {
			t.Fatal(data)
		}
		seen := map[string]bool{}
		web := platform == "web" || platform == "web-mac"
		for _, c := range list(data["commands"]) {
			item := obj(c)
			id := str(item, "id")
			if seen[id] || id == "" {
				t.Fatal(item)
			}
			seen[id] = true
			for _, k := range list(item["keys"]) {
				if e := checkShortcut(id, k.(string), web, platform == "desktop-mac" || platform == "web-mac"); e != nil {
					t.Fatal(id, k, e)
				}
			}
		}
		put := func(id string, keys []string, revision any, want int) M {
			t.Helper()
			return agentAPI(t, s, "PUT", path, M{"action": id, "revision": revision, "keys": keys}, want)
		}
		for _, combo := range []string{"K", "Shift+D", "Mod+K", "Mod+W", "Meta+M", "Ctrl+AltGraph+F", "Mod+Shift+Shift+Y", "Mod+Alt+Enter", "Mod+Enter", "Mod+Alt+Space"} {
			put("approveToolRequest", []string{combo}, "", 400)
		}
		put("renameChat", []string{"Mod+K"}, "", 400)
		put("unknown", []string{"Mod+J"}, "", 400)
		if web {
			put("renameChat", []string{"Mod+T"}, "", 400)
		}
		next := put("renameChat", []string{"Mod+Alt+Y", "Mod+Shift+D"}, "", 200)
		put("openCommandPalette", []string{}, "", 400)
		next = put("openCommandPalette", []string{}, next["revision"], 200)
		next = put("renameChat", []string{"Mod+K"}, next["revision"], 200)
		agentAPI(t, s, "PUT", path, M{"revision": next["revision"], "action": "openCommandPalette", "reset": true}, 400)
		agentAPI(t, s, "PUT", path, M{"revision": next["revision"], "reset_all": true}, 200)
		reloaded := agentAPI(t, s, "GET", path, nil, 200)
		if encode(reloaded["commands"]) != encode(data["commands"]) {
			t.Fatal("defaults changed")
		}
	}
}

func TestThreadBulkChanges(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	alt := queueThread(t, s)
	solo := queueThread(t, s)
	if _, e := s.db.Exec("UPDATE chat_threads SET pair_id='pair' WHERE id=? OR id=?", id, alt); e != nil {
		t.Fatal(e)
	}
	patch := func(action string, ids ...string) M {
		t.Helper()
		return agentAPI(
			t,
			s,
			"PATCH",
			"chat/threads",
			M{"action": action, "ids": ids, "title": "changed", "confirmed": true},
			200,
		)
	}
	all := func() []any { return list(agentAPI(t, s, "GET", "chat/threads", nil, 200)["threads"]) }
	if n := patch("pin", id, solo); len(list(n["pinned"])) != 2 {
		t.Fatal(n)
	}
	patch("rename", alt)
	patch("archive", id)
	patch("unread", id)
	agentAPI(t, s, "PATCH", "chat/threads", M{"action": "delete", "ids": []string{id}}, 400)
	agentAPI(t, s, "PATCH", "chat/threads", M{"action": "restore", "ids": []string{id, "invalid"}}, 400)
	for _, item := range all() {
		v := obj(item)
		pair := v["id"] != solo
		if pair != (v["archived"] == true) || pair != (v["unread"] == true) || pair != (v["title"] == "changed") {
			t.Fatal(item)
		}
	}
	patch("read_all")
	patch("restore", id)
	for _, item := range all() {
		if obj(item)["unread"] == true || obj(item)["archived"] == true {
			t.Fatal(item)
		}
	}
	if n := patch("delete", alt); len(list(n["pinned"])) != 1 || len(all()) != 1 || obj(all()[0])["id"] != solo {
		t.Fatal(n)
	}
}
