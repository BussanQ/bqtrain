package native

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"net/http/httptest"
	"strings"
	"testing"
)

func personCall(t *testing.T, s *Service, method, path string, body []byte, status int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, "/api/characters/"+path, bytes.NewReader(body))
	out := httptest.NewRecorder()
	if !s.Handle(out, req) || out.Code != status {
		t.Fatalf("%s %d %s", path, out.Code, out.Body.String())
	}
	return out.Body.Bytes()
}

func cardArchive(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for k, b := range files {
		f, e := z.Create(k)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = f.Write(b); e != nil {
			t.Fatal(e)
		}
	}
	if e := z.Close(); e != nil {
		t.Fatal(e)
	}
	return buf.Bytes()
}

func TestPersonPortableCards(t *testing.T) {
	s := testService(t)
	api := func(method, path string, m M) M { t.Helper(); return agentAPI(t, s, method, "characters"+path, m, 200) }
	assistant := api(
		"POST",
		"",
		M{
			"name":     "向导",
			"firstMes": "你好 {{user}}",
			"favorite": true,
			"model":    M{"id": "private-model", "variant": "q4"},
			"voice":    M{"engine": "system"},
			"assistant": M{
				"starters":    []string{"help"},
				"temperature": 0.25,
				"thinking":    false,
				"mcpServers":  []string{"private-connection"},
				"codeTools":   true,
			},
		},
	)
	id := str(assistant, "id")
	saved := api(
		"PUT",
		"/preferences",
		M{"defaultAssistant": id, "replyOrder": "list", "view": "stage", "avatars": "square"},
	)
	if saved["defaultAssistant"] != id {
		t.Fatal(saved)
	}
	agentAPI(t, s, "PUT", "characters/preferences", M{"budget": -1}, 400)
	api("POST", "/personas", M{"name": "小林", "isDefault": true})
	thread := api("POST", "/chats", M{"characterIds": []string{id}})
	chat := str(thread, "threadId")
	if obj(thread["settings"])["view"] != "stage" {
		t.Fatal(thread)
	}
	row, e := one(s.db, threads+" WHERE id=?", chat)
	if e != nil || obj(row["settings"])["temperature"] != .25 || obj(row["settings"])["permissionMode"] != "ask" ||
		row["modelGgufVariant"] != "q4" {
		t.Fatal(e, row)
	}
	greet, e := one(s.db, messages, chat)
	if e != nil || chatContentText(greet) != "你好 小林" {
		t.Fatal(e, greet)
	}
	data := api("GET", "", nil)
	if num(obj(list(data["characters"])[0]), "chatCount") != 1 {
		t.Fatal(data)
	}
	portable := api("GET", "/"+id+"/export?format=json", nil)
	if portable["spec"] != "chara_card_v2" || obj(portable["data"])["first_mes"] != "你好 {{user}}" ||
		strings.Contains(encode(portable), "private-") {
		t.Fatal(portable)
	}
	png := personCall(t, s, "GET", id+"/export?format=png", nil, 200)
	raw, avatar, e := readCharacterCard(bytes.NewReader(png))
	if e != nil || len(avatar) == 0 || obj(raw["assistant"])["temperature"] != .25 ||
		obj(raw["assistant"])["codeTools"] != nil {
		t.Fatal(e, raw)
	}
	v3 := M{
		"spec":         "chara_card_v3",
		"spec_version": "3.0",
		"data": M{
			"name":                      "沿岸",
			"first_mes":                 "{{char}}",
			"alternate_greetings":       []string{"晚上好，{{user}}"},
			"post_history_instructions": "note",
			"assets":                    []M{{"type": "icon", "uri": "embeded://assets/icon.png"}},
		},
	}
	pic, _ := encodeMediaPNG(image.NewRGBA(image.Rect(0, 0, 20, 20)))
	packageData := cardArchive(
		t,
		map[string][]byte{"card.json": []byte(encode(v3)), "assets/icon.png": pic, "script.js": []byte("ignored")},
	)
	personCall(t, s, "POST", id+"/replace", packageData, 200)
	replaced := api("GET", "/"+id, nil)
	if replaced["name"] != "沿岸" || replaced["favorite"] != true || obj(replaced["model"])["id"] != "private-model" ||
		obj(replaced["voice"])["engine"] != "system" ||
		replaced["postHistoryInstructions"] != "note" ||
		replaced["createdAt"] != assistant["createdAt"] {
		t.Fatal(replaced)
	}
	if api("GET", "/preferences", nil)["defaultAssistant"] != "" {
		t.Fatal("deleted assistant active")
	}
	identity := api("POST", "/"+id+"/persona", M{})
	if identity["hasAvatar"] != true || identity["isDefault"] != false {
		t.Fatal(identity)
	}
	scene := api("POST", "/chats", M{"characterIds": []string{id}, "greeting": 1, "personaId": nil, "userName": "老师"})
	msg, e := one(s.db, messages, scene["threadId"])
	if e != nil || chatContentText(msg) != "晚上好，老师" {
		t.Fatal(e, msg)
	}
	archived := personCall(t, s, "GET", "batch/export?id="+id, nil, 200)
	var response M
	if e = json.Unmarshal(personCall(t, s, "POST", "batch/import", archived, 200), &response); e != nil ||
		num(response, "imported") != 1 {
		t.Fatal(e, response)
	}
	broken := cardArchive(t, map[string][]byte{"good.json": []byte(encode(portable)), "invalid.json": []byte("{}")})
	personCall(t, s, "POST", "batch/import", broken, 400)
	if len(list(api("GET", "", nil)["characters"])) != 2 {
		t.Fatal("partial import")
	}
	obj(v3["data"])["assets"] = []M{{"type": "icon", "uri": "embeded://../outside.png"}}
	personCall(t, s, "POST", "import", cardArchive(t, map[string][]byte{"card.json": []byte(encode(v3))}), 400)
	api("POST", "/batch/delete", M{"ids": []string{id}})
	if _, e = one(s.db, threads+" WHERE id=?", chat); e != nil {
		t.Fatal("history deleted")
	}
}
