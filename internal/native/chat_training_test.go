package native

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const corpusPath = "chat/export?scope=selected&format=training&archived=all"

func corpusFixture(t *testing.T, s *Service) M {
	t.Helper()
	for _, id := range []string{"one", "two", "empty"} {
		if e := putThread(s.db, M{"id": id, "title": "private title", "modelType": "base", "createdAt": 1, "updatedAt": 3, "archived": id == "two", "settings": M{"systemPrompt": "hidden prompt"}}); e != nil {
			t.Fatal(e)
		}
		if id == "empty" {
			continue
		}
		seq := 0
		add := func(k, role, parent, text string, meta M) {
			seq++
			if parent != "" {
				parent = id + parent
			}
			row := M{"threadId": id, "id": id + k, "parentId": parent, "role": role, "createdAt": seq,
				"metadata": meta, "attachments": []M{{"name": "private file", "data": "file data"}},
				"content": []M{
					{"type": "reasoning", "text": "private reasoning"},
					{"type": "tool-call", "result": "private result"},
					{"type": "text", "text": text},
				}}
			if e := putMessage(s.db, row); e != nil {
				t.Fatal(e)
			}
		}
		add("s", "system", "", "style rule", nil)
		add("q", "user", "s", "Question", nil)
		add("a", "assistant", "q", "<think>private chain</think>Answer", M{"generationStatus": "completed"})
		add("q2", "user", "a", "Another\nquestion", nil)
		add("a2", "assistant", "q2", "Another answer", nil)
		add("q3", "user", "a2", "pending question", nil)
		add("a3", "assistant", "q3", "unfinished", M{"generationStatus": "failed"})
		add("alt", "assistant", "q", "other branch", nil)
		agentAPI(t, s, "PUT", "chat/threads/"+id+"/branch", M{"tip": id + "a3"}, 200)
	}
	return M{"action": "preview", "ids": []string{"one", "two", "empty"}}
}
func TestChatTrainingCorpus(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := testService(t)
	m := corpusFixture(t, s)
	preview := agentAPI(t, s, "POST", corpusPath, m, 200)
	if num(preview, "rows") != 1 || num(preview, "turns") != 2 || num(preview, "duplicates") != 1 ||
		num(preview, "skipped") != 1 {
		t.Fatal(preview)
	}
	for _, x := range []string{"private", "pending", "unfinished", "style rule", "hidden prompt", "other branch", "file data"} {
		if strings.Contains(encode(preview), x) {
			t.Fatal("unexpected content", x)
		}
	}
	m["digest"] = preview["digest"]
	m["action"] = "store"
	agentAPI(t, s, "POST", corpusPath, m, 400)
	m["confirmed"] = true
	stored := agentAPI(t, s, "POST", corpusPath, m, 200)
	path := str(stored, "stored_path")
	if filepath.Dir(path) != s.datasetUploadDir() || !strings.HasSuffix(path, ".jsonl") {
		t.Fatal(stored)
	}
	again := agentAPI(t, s, "POST", corpusPath, m, 200)
	if again["stored_path"] != path {
		t.Fatal("duplicate saved")
	}
	data, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	var row corpusRow
	if json.Unmarshal(data, &row) != nil || len(row.Messages) != 4 || row.Messages[1].Content != "Answer" ||
		row.Messages[2].Content != "Another\nquestion" ||
		row.Messages[3].Role != "assistant" {
		t.Fatal(string(data))
	}
	info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": path}, 200)
	if info["detected_format"] == "unknown" || info["detected_format"] == nil {
		t.Fatal(info)
	}
	m["action"] = "download"
	w := httptest.NewRecorder()
	download := httptest.NewRequest("POST", "/api/"+corpusPath, strings.NewReader(encode(m)))
	download.Header.Set("Content-Type", "application/json")
	if !s.Handle(w, download) || w.Code != 200 || w.Body.String() != string(data) {
		t.Fatal(w.Code, w.Body.String())
	}
	m["action"] = "store"
	m["include_system"] = true
	agentAPI(t, s, "POST", corpusPath, m, 400)
	m["action"] = "preview"
	m["split_turns"] = true
	next := agentAPI(t, s, "POST", corpusPath, m, 200)
	if num(next, "rows") != 2 || num(next, "duplicates") != 2 || !strings.Contains(encode(next), "style rule") {
		t.Fatal(next)
	}
	m["action"] = "store"
	m["digest"] = next["digest"]
	agentAPI(t, s, "PUT", "chat/threads/one/branch", M{"tip": "onealt"}, 200)
	agentAPI(t, s, "POST", corpusPath, m, 400)
	req := httptest.NewRequest("POST", "/api/"+corpusPath, strings.NewReader(encode(m)))
	w = httptest.NewRecorder()
	req.Header.Set("Content-Type", "application/json")
	s.Handle(w, req.WithContext(context.WithValue(req.Context(), limitedRemoteKey{}, true)))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
