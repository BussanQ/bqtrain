package native

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComposeReviewAndBranch(t *testing.T) {
	s := testService(t)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "secret") || strings.Contains(string(b), "tools") {
			t.Error("unexpected context", string(b))
		}
		if strings.Contains(string(b), "创建一个可复用的助手") {
			respond(
				w,
				200,
				M{
					"choices": []M{
						{
							"message": M{
								"content": `{"name":"review","description":"review data","emoji":"A","codeTools":true,"model":"injected","starters":["first"]}`,
							},
						},
					},
				},
			)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"revised"}}]}`)
	}))
	defer fake.Close()
	s.models = []*server{{id: "tiny", base: fake.URL}}
	s.set("bq_memory", M{"enabled": true, "text": "secret"})
	failed := M{"kind": "continue", "provider": "dummy", "model": "tiny", "text": "old"}
	agentAPI(t, s, "POST", "chat/compose", failed, 400)
	draft := agentAPI(
		t,
		s,
		"POST",
		"chat/compose",
		M{"kind": "assistant", "model": "tiny", "text": "review", "tools": "secret", "messages": "secret"},
		200,
	)
	if obj(draft["draft"])["name"] != "review" || strings.Contains(encode(draft), "codeTools") ||
		strings.Contains(encode(draft), "injected") {
		t.Fatal(draft)
	}
	if result := agentAPI(t, s, "POST", "chat/compose", M{"kind": "rewrite", "model": "tiny", "text": "hi"}, 200); result["text"] != "revised" {
		t.Fatal(result)
	}
	thread := queueThread(t, s)
	if e := putMessage(s.db, M{"threadId": thread, "id": "u", "role": "user", "createdAt": 2, "content": "hi"}); e != nil {
		t.Fatal(e)
	}
	if e := putMessage(s.db, M{"threadId": thread, "id": "a", "role": "assistant", "createdAt": 3, "content": []M{{"type": "text", "text": "old"}, {"type": "tool-call", "toolName": "web_search"}}}); e != nil {
		t.Fatal(e)
	}
	path := "chat/threads/" + thread
	agentAPI(t, s, "POST", path+"/revise", M{"id": "a", "original": "old", "text": "old more", "continued": true}, 400)
	agentAPI(t, s, "POST", path+"/revise", M{"id": "a", "original": "stale", "text": "new"}, 400)
	revised := agentAPI(t, s, "POST", path+"/revise", M{"id": "a", "original": "old", "text": "new"}, 200)
	if revised["parentId"] != "u" || obj(revised["metadata"])["revisedFrom"] != "a" ||
		strings.Contains(encode(revised), "web_search") {
		t.Fatal(revised)
	}
	extended := agentAPI(
		t,
		s,
		"POST",
		path+"/revise",
		M{"id": revised["id"], "original": "new", "text": "new more", "continued": true},
		200,
	)
	if extended["parentId"] != "u" || obj(extended["metadata"])["continued"] != true {
		t.Fatal(extended)
	}
	agentAPI(t, s, "PUT", path+"/branch", M{"tip": "missing"}, 400)
	agentAPI(t, s, "PUT", path+"/branch", M{"tip": "a"}, 200)
	opened := agentAPI(t, s, "GET", path+"/messages", nil, 200)
	if opened["tip"] != "a" || len(list(opened["messages"])) != 5 || !strings.Contains(encode(opened), "web_search") {
		t.Fatal(opened)
	}
}
