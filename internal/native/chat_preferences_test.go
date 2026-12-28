package native

import (
	"strings"
	"testing"
)

func TestChatSampleSettings(t *testing.T) {
	s := testService(t)
	if _, err := s.db.Exec("INSERT INTO chat_settings VALUES('editCustomPresets',?,datetime('now'))", encode(M{"old": M{"name": "old", "params": M{"temperature": 0.47}}})); err != nil {
		t.Fatal(err)
	}
	get := func() M {
		t.Helper()
		return obj(agentAPI(t, s, "GET", "chat/settings", nil, 200)["settings"])
	}
	put := func(patch M, status int) M {
		t.Helper()
		return obj(agentAPI(t, s, "PUT", "chat/settings", patch, status)["settings"])
	}
	if presets := list(get()["customPresets"]); len(presets) != 1 || obj(presets[0])["name"] != "old" {
		t.Fatal(presets)
	}
	put(
		M{
			"continueOnClose":        false,
			"rememberParamsPerModel": true,
			"inferenceParams":        M{"systemPrompt": "common", "maxTokens": 22, "seed": nil},
			"editCustomPresets": M{
				"balanced": M{
					"name":   "balanced",
					"params": M{"systemPrompt": "answer", "reasoningEnabled": true, "reasoningEffort": "medium"},
				},
			},
		},
		200,
	)
	for _, bad := range []M{
		{"editCustomPresets": M{"one": M{"name": "two"}}},
		{"editModelParams": M{"model": M{"permissionMode": "auto"}}},
		{"inferenceParams": M{"topP": 2}},
		{"inferenceParams": M{"seed": 4.1}},
		{"rememberParamsPerModel": "false"},
		{"inferenceParamsByModel": M{"injected": M{"mcpEnabledForChat": true}}},
		{"temporaryByDefault": true, "compactPercent": 100},
		{"projectAttachments": "true"},
	} {
		put(bad, 400)
	}
	key := "local\x00Q4"
	put(M{"editModelParams": M{key: M{"temperature": 0.4, "systemPrompt": "local prompt"}}}, 200)
	put(M{"editModelParams": M{"external::p::model": M{"systemPrompt": "provider prompt", "temperature": 0.8}}}, 200)
	saved := get()
	if saved["temporaryByDefault"] != nil || saved["continueOnClose"] != false ||
		len(list(saved["customPresets"])) != 2 ||
		saved["editCustomPresets"] != nil {
		t.Fatal(saved)
	}
	for _, p := range []struct{ id, q, prompt string }{
		{"local", "Q4", "local prompt"}, {"local", "Q8", "common"}, {"local", "", "common"},
		{"external::p::model", "", "provider prompt"}, {"external::q::model", "", "common"},
	} {
		rec := chatDefaultsForModel(saved, p.id, p.q)
		if rec["systemPrompt"] != p.prompt || num(rec, "maxTokens") != 22 {
			t.Fatal(rec)
		}
	}
	put(
		M{
			"editCustomPresets": M{"old": nil, "balanced": M{"name": "balanced", "params": M{"temperature": 0.8}}},
			"editModelParams":   M{key: nil},
		},
		200,
	)
	saved = get()
	if len(list(saved["customPresets"])) != 1 || len(obj(saved["inferenceParamsByModel"])) != 1 ||
		strings.Contains(encode(saved), "local prompt") {
		t.Fatal(saved)
	}
	put(M{"rememberParamsPerModel": false, "editCustomPresets": M{"balanced": nil}}, 200)
	saved = get()
	if encode(saved["customPresets"]) != "[]" ||
		chatDefaultsForModel(saved, "external::p::model", "")["systemPrompt"] != "common" {
		t.Fatal(saved)
	}
}

func TestSaveTemporaryConversation(t *testing.T) {
	s := testService(t)
	first := queueThread(t, s)
	id := randomID()
	msg := func(key, role, parent string) M {
		m := M{"id": key, "threadId": id, "role": role, "createdAt": 101, "content": []M{{"type": "text", "text": key}}}
		if parent != "" {
			m["parentId"] = parent
		}
		return m
	}
	v := M{"id": id, "title": "now saved", "modelId": "m", "modelType": "base", "createdAt": 100}
	for _, bad := range [][]M{
		{}, {msg("u", "user", ""), msg("parent-"+first, "assistant", "u")},
		{msg("u", "user", "parent-"+first)},
		{msg("u", "user", "a"), msg("a", "assistant", "u")},
	} {
		v["initialMessages"] = bad
		agentAPI(t, s, "POST", "chat/threads", v, 400)
		if len(list(agentAPI(t, s, "GET", "chat/threads", nil, 200)["threads"])) != 1 {
			t.Fatal("partial thread")
		}
	}
	v["initialMessages"] = []M{msg("u", "user", ""), msg("a", "assistant", "u"), msg("alt", "assistant", "u")}
	out := agentAPI(t, s, "POST", "chat/threads", v, 200)
	if out["initialMessages"] != nil || out["id"] != id {
		t.Fatal(out)
	}
	data := agentAPI(t, s, "GET", "chat/threads/"+id+"/messages", nil, 200)
	if len(list(data["messages"])) != 3 || obj(list(data["messages"])[2])["parentId"] != "u" {
		t.Fatal(data)
	}
	agentAPI(t, s, "POST", "chat/threads", v, 400)
}

func TestProjectAttachmentSharing(t *testing.T) {
	s := testService(t)
	for _, id := range []string{"first", "other"} {
		workspaceRequest(t, s, "POST", "chat/projects", M{"id": id, "name": id}, 200)
	}
	tid := queueThread(t, s)
	move := func(project string) {
		t.Helper()
		if _, err := s.db.Exec("UPDATE chat_threads SET project_id=? WHERE id=?", project, tid); err != nil {
			t.Fatal(err)
		}
	}
	move("first")
	message := M{"id": "question", "threadId": tid, "role": "user", "createdAt": 1, "content": []M{},
		"attachments": []M{
			{"id": "private", "name": "private.txt"},
			{
				"id":            "share",
				"name":          "share.txt",
				"sharedProject": "first",
				"content":       []M{{"type": "text", "text": "fixture-content"}},
			},
		}}
	if e := putMessage(s.db, message); e != nil {
		t.Fatal(e)
	}
	const path = "chat/project-attachments"
	files := func(project string) []any {
		return list(agentAPI(t, s, "GET", path+"?project="+project, nil, 200)["files"])
	}
	result := files("first")
	if len(result) != 1 || len(files("other")) > 0 || strings.Contains(encode(result), "fixture-content") {
		t.Fatal(result)
	}
	args := obj(result[0])
	args["project"] = "first"
	got := obj(agentAPI(t, s, "POST", path, args, 200)["attachment"])
	if !strings.Contains(encode(got), "fixture-content") || got["sharedProject"] != nil {
		t.Fatal(got)
	}
	args["slot"] = 0
	agentAPI(t, s, "POST", path, args, 400)
	args["slot"] = 1
	move("other")
	if len(files("other")) > 0 || len(files("first")) > 0 {
		t.Fatal("leaked after move")
	}
	agentAPI(t, s, "POST", path, args, 400)
	move("first")
	agentAPI(t, s, "DELETE", path, args, 200)
	agentAPI(t, s, "POST", path, args, 400)
	if len(files("first")) != 0 {
		t.Fatal("still shared")
	}
	if row, e := one(s.db, messages, tid); e != nil || row == nil {
		t.Fatal(e)
	}
	row, e := one(s.db, messages+" AND id=?", tid, "question")
	if e != nil || len(list(row["attachments"])) != 2 || !strings.Contains(encode(row), "fixture-content") {
		t.Fatal(e, row)
	}
}

func TestFirstMessageTitle(t *testing.T) {
	s := testService(t)
	create := func(id string) M {
		return agentAPI(
			t,
			s,
			"POST",
			"chat/threads",
			M{
				"id":        id,
				"title":     "New chat",
				"titleHint": "\n# 这是新会话的第一句话。后文。\n补充",
				"modelType": "base",
				"createdAt": now(),
			},
			200,
		)
	}
	if m := create("first"); m["title"] != "这是新会话的第一句话。" || m["titleHint"] != nil {
		t.Fatal(m)
	}
	agentAPI(t, s, "PUT", "chat/settings", M{"autoTitleNewChats": "false"}, 400)
	agentAPI(t, s, "PUT", "chat/settings", M{"autoTitleNewChats": false}, 200)
	if m := create("second"); m["title"] != "New chat" || m["titleHint"] != nil {
		t.Fatal(m)
	}
	if m := agentAPI(t, s, "GET", "chat/threads/first", nil, 200); m["title"] != "这是新会话的第一句话。" {
		t.Fatal("renamed existing chat")
	}
}
