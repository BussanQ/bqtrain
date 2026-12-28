package native

import (
	"strings"
	"testing"
)

func TestChatForkNavigation(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	if _, err := s.db.Exec("UPDATE chat_threads SET model_type='model2',pair_id='test',archived=1 WHERE id=?", thread); err != nil {
		t.Fatal(err)
	}
	base := "chat/threads/" + thread
	for i, key := range []string{"left", "right", "pending"} {
		if err := putMessage(s.db, M{"id": key, "threadId": thread, "parentId": "parent-" + thread, "role": "assistant", "createdAt": 5 - i, "metadata": M{"bookmark": 12, "generationSettled": key != "pending"}, "content": key}); err != nil {
			t.Fatal(err)
		}
	}
	for _, key := range []string{"unavailable", "pending"} {
		agentAPI(t, s, "POST", base+"/fork", M{"newThreadId": "bad", "messageId": key}, 400)
	}
	agentAPI(t, s, "POST", base+"/fork", M{"messageId": "left", "newThreadId": "../x"}, 400)
	child := randomID()
	created := obj(agentAPI(t, s, "POST", base+"/fork", M{"newThreadId": child, "messageId": "right"}, 200)["thread"])
	path := "chat/threads/" + child
	record := agentAPI(t, s, "GET", path, nil, 200)
	for _, v := range []M{created, record} {
		if v["forkedFromThreadId"] != thread || v["forkedFromMessageId"] != "right" ||
			v["forkBoundaryMessageId"] == "right" ||
			v["forkBoundaryMessageId"] == nil ||
			v["archived"] != false ||
			v["pairId"] != nil ||
			v["modelType"] != "base" {
			t.Fatal(v)
		}
	}
	copied := agentAPI(t, s, "GET", path+"/messages", nil, 200)
	msgs := list(copied["messages"])
	if len(msgs) != 2 || copied["tip"] != record["forkBoundaryMessageId"] || obj(msgs[1])["id"] != copied["tip"] ||
		obj(msgs[1])["content"] != "right" ||
		obj(msgs[1])["parentId"] != obj(msgs[0])["id"] ||
		strings.Contains(encode(msgs), "bookmark") {
		t.Fatal(copied)
	}
	if !strings.Contains(encode(agentAPI(t, s, "GET", base+"/messages", nil, 200)), "bookmark") {
		t.Fatal("source bookmark removed")
	}
	if len(list(agentAPI(t, s, "GET", "chat/threads", nil, 200)["threads"])) != 2 {
		t.Fatal("unexpected child persisted")
	}
	if _, e := s.db.Exec("DELETE FROM chat_threads WHERE id=?", thread); e != nil {
		t.Fatal(e)
	}
	if e := putThread(s.db, M{"id": thread, "modelType": "base", "title": "new", "createdAt": 8}); e != nil {
		t.Fatal(e)
	}
	after := agentAPI(t, s, "GET", path, nil, 200)
	if after["forkedFromThreadId"] != nil || after["forkedFromMessageId"] != nil ||
		after["forkBoundaryMessageId"] != copied["tip"] {
		t.Fatal(after)
	}
	if len(list(agentAPI(t, s, "GET", path+"/messages", nil, 200)["messages"])) != 2 {
		t.Fatal("lost child messages")
	}
}

func TestChatForkFlatImport(t *testing.T) {
	s := testService(t)
	id := queueThread(t, s)
	for i, key := range []string{"a", "b", "c"} {
		if e := putMessage(s.db, M{"threadId": id, "id": key, "role": "user", "content": key, "createdAt": 2 + i}); e != nil {
			t.Fatal(e)
		}
	}
	agentAPI(t, s, "POST", "chat/threads/"+id+"/fork", M{"newThreadId": "copy", "messageId": "b"}, 200)
	msgs := list(agentAPI(t, s, "GET", "chat/threads/copy/messages", nil, 200)["messages"])
	if len(msgs) != 3 || obj(msgs[2])["content"] != "b" || obj(msgs[2])["parentId"] != obj(msgs[1])["id"] {
		t.Fatal(msgs)
	}
	for _, input := range [][]M{{{"id": "a", "parentId": "a"}}, {{"id": "a", "parentId": "b"}, {"id": "b", "parentId": "a"}}, {{"id": "a", "parentId": "deleted"}}} {
		if _, err := forkPrefix(input, "a"); err == nil {
			t.Fatal(input)
		}
	}
}
