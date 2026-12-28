package native

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func queueThread(t *testing.T, s *Service) string {
	t.Helper()
	id := randomID()
	if e := putThread(s.db, M{"id": id, "title": "fixture", "modelType": "base", "createdAt": 1, "updatedAt": 1}); e != nil {
		t.Fatal(e)
	}
	if e := putMessage(s.db, M{"id": "parent-" + id, "threadId": id, "role": "assistant", "content": []M{}, "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	return id
}

func TestPromptQueueTransactions(t *testing.T) {
	s := testService(t)
	thread := queueThread(t, s)
	root := "chat/threads/" + thread + "/prompt-queue"
	if q := agentAPI(t, s, "GET", root, nil, 200); encode(q["items"]) != "[]" {
		t.Fatal(q)
	}
	update := func(action string, version int, opts M, status int) M {
		opts["action"], opts["version"] = action, version
		return agentAPI(t, s, "POST", root, opts, status)
	}
	first := str(update("add", 0, M{"text": "first", "target": "fixture"}, 200), "added")
	update("add", 0, M{"text": "second", "target": "fixture"}, 400)
	second := str(update("add", 1, M{"text": "second", "target": "fixture"}, 200), "added")
	update("edit", 2, M{"id": second, "text": "edited"}, 200)
	update("move", 3, M{"id": second, "index": 0}, 200)
	update("pause", 4, M{}, 200)
	if q := agentAPI(t, s, "GET", root, nil, 200); q["paused"] != true ||
		str(obj(list(q["items"])[0]), "text") != "edited" {
		t.Fatal(q)
	}
	params := M{"id": second, "parentId": "parent-" + thread, "target": "fixture"}
	update("send", 5, params, 400)
	params["immediate"] = true
	params["target"] = "other"
	update("send", 5, params, 400)
	params["target"] = "fixture"
	update("send", 5, params, 200)
	update("resume", 6, M{}, 200)
	var wait sync.WaitGroup
	status := make(chan int, 2)
	for range 2 {
		wait.Go(func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(
				"POST",
				"/api/"+root,
				strings.NewReader(
					encode(M{"id": first, "action": "send", "version": 7, "parentId": second, "target": "fixture"}),
				),
			)
			req.Header.Set("Content-Type", "application/json")
			s.Handle(w, req)
			status <- w.Code
		})
	}
	wait.Wait()
	if a, b := <-status, <-status; a+b != 600 || a == b {
		t.Fatal("two simultaneous sends", a, b)
	}
	if q := agentAPI(t, s, "GET", root, nil, 200); encode(q["items"]) != "[]" || num(q, "version") != 8 {
		t.Fatal(q)
	}
	if rows := list(agentAPI(t, s, "GET", "chat/threads/"+thread+"/messages", nil, 200)["messages"]); len(rows) != 3 ||
		obj(rows[2])["parentId"] != second {
		t.Fatal(rows)
	}
	agentAPI(t, s, "DELETE", "chat/threads", M{"ids": []string{thread}}, 200)
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM bq_prompt_queue WHERE thread=?", thread).Scan(&n); err != nil ||
		n != 0 {
		t.Fatal(n, err)
	}
}
