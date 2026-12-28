package native

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestProviderLegacy(t *testing.T) {
	root := t.TempDir()
	auth, e := openDB(filepath.Join(root, "studio", "auth", "auth.db"))
	if e != nil {
		t.Fatal(e)
	}
	key := []byte(strings.Repeat("a", 32))
	_, e = auth.Exec(
		"CREATE TABLE app_secrets(key TEXT PRIMARY KEY,value TEXT NOT NULL);INSERT INTO app_secrets VALUES('credential_encryption_key_v1',?)",
		hex.EncodeToString(key),
	)
	auth.Close()
	if e != nil {
		t.Fatal(e)
	}
	db, e := openDB(filepath.Join(root, "studio", "studio.db"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(schema + `CREATE TABLE llm_providers(id TEXT PRIMARY KEY,provider_type TEXT,display_name TEXT,base_url TEXT,is_enabled INTEGER,created_at TEXT,updated_at TEXT,legacy TEXT);
 INSERT INTO llm_providers VALUES('old','custom','legacy','http://localhost:1234/v1',1,'a','a','retained');`); e != nil {
		t.Fatal(e)
	}
	block, _ := aes.NewCipher(key)
	gcm, _ := cipher.NewGCM(block)
	nonce := []byte("test-nonce-1")
	sealed := gcm.Seal(
		nil,
		nonce,
		[]byte("legacy-synthetic"),
		[]byte("unsloth-studio-credential\x00provider_api_key\x00old"),
	)
	_, e = db.Exec("INSERT INTO credential_secrets VALUES('provider_api_key','old',1,?,?,'a','a')", nonce, sealed)
	db.Close()
	if e != nil {
		t.Fatal(e)
	}
	s, e := New(t.Context(), root, hostenv.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	srv, e := s.externalServer("old", "fixture")
	if e != nil || srv.external.key != "legacy-synthetic" {
		t.Fatal("legacy credential not usable", e)
	}
	if _, e = s.providers(httptest.NewRequest("PUT", "/api/providers/old", nil), "old", M{"display_name": "new"}); e != nil {
		t.Fatal(e)
	}
	row, e := one(s.db, "SELECT legacy,display_name FROM llm_providers")
	if e != nil || row["legacy"] != "retained" || row["display_name"] != "new" {
		t.Fatal(row, e)
	}
}

func TestExternalProtocols(t *testing.T) {
	s := testService(t)
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var m M
		if json.NewDecoder(r.Body).Decode(&m) != nil || m["provider_id"] != nil || m["session_id"] != nil ||
			m["thread_id"] != nil ||
			m["temperature"] != 0.4 {
			t.Error("bad fields")
		}
		if r.URL.Path == "/v1/responses" {
			if m["max_output_tokens"] != float64(32) || m["messages"] != nil ||
				!strings.Contains(encode(m["input"]), "input_image") ||
				!strings.Contains(encode(m["input"]), "input_text") ||
				obj(m["text"])["format"] == nil {
				t.Error("bad Responses mapping")
			}
			if m["stream"] == true {
				fmt.Fprint(
					w,
					"data: {\"type\":\"response.output_text.delta\",\"delta\":\"text\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":2,\"output_tokens\":1}}}\n\n",
				)
			} else {
				fmt.Fprint(w, `{"output":[{"content":[{"type":"output_text","text":"text"}]}],"usage":{"input_tokens":2,"output_tokens":1}}`)
			}
			return
		}
		if r.URL.Path != "/v1/chat/completions" || !strings.Contains(encode(m["messages"]), "image_url") {
			t.Error("bad Chat mapping")
		}
		if m["stream"] == true {
			fmt.Fprint(
				w,
				"data: {\"choices\":[{\"delta\":{\"content\":\"text\"}}],\"usage\":{\"completion_tokens\":1}}\n\ndata: [DONE]\n\n",
			)
		} else {
			fmt.Fprint(w, `{"choices":[{"message":{"content":"text"}}],"usage":{"completion_tokens":1}}`)
		}
	}))
	defer h.Close()
	for _, preset := range providerPresets {
		for _, protocol := range []string{"responses", "chat_completions"} {
			v, e := s.providers(
				httptest.NewRequest("POST", "/api/providers/", nil),
				"",
				M{
					"provider_type":     preset.kind,
					"base_url":          h.URL + "/v1",
					"api_type":          protocol,
					"display_name":      "fixture",
					"max_output_tokens": 32,
				},
			)
			if e != nil {
				t.Fatal(e)
			}
			p := obj(v)
			for _, stream := range []bool{true, false} {
				req := M{
					"provider_id":     p["id"],
					"session_id":      "private",
					"external_model":  "test",
					"temperature":     0.4,
					"max_tokens":      128,
					"stream":          stream,
					"response_format": M{"type": "json_object"},
					"messages": []any{
						M{
							"role": "user",
							"content": []any{
								M{"type": "image_url", "image_url": M{"url": "data:image/png;base64,AA=="}},
								M{"type": "text", "text": "hello"},
							},
						},
					},
				}
				rec := httptest.NewRecorder()
				_, e = s.chat(rec, httptest.NewRequest("POST", "/", nil), "inference/chat/completions", req)
				result := rec.Body.String()
				if e != sent || !strings.Contains(result, `"content":"text"`) ||
					!strings.Contains(result, `"completion_tokens":1`) ||
					stream != strings.Contains(result, "[DONE]") {
					t.Fatal(protocol, e, result)
				}
			}
		}
	}
	// Each compatible preset is exercised in both protocols, with and without SSE.
	if len(providerPresets) != 29 || int(calls.Load()) != 4*len(providerPresets) {
		t.Fatal(calls.Load())
	}
}

func TestExternalRunRecovery(t *testing.T) {
	s := testService(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		if r.URL.Path == "/fail/chat/completions" {
			w.WriteHeader(429)
			fmt.Fprint(w, "sensitive upstream diagnostic")
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer h.Close()
	if e := putThread(s.db, M{"id": "thread", "title": "t", "modelType": "base", "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	if e := putMessage(s.db, M{"role": "user", "threadId": "thread", "id": "user", "createdAt": 1}); e != nil {
		t.Fatal(e)
	}
	for _, mode := range []string{"fail", "cancel"} {
		v, e := s.providers(
			httptest.NewRequest("POST", "/", nil),
			"",
			M{"provider_type": "custom", "base_url": h.URL + "/" + mode, "display_name": "fixture"},
		)
		if e != nil {
			t.Fatal(e)
		}
		req := M{
			"runId":              mode,
			"threadId":           "thread",
			"userMessageId":      "user",
			"assistantMessageId": "a-" + mode,
			"requestPayload": M{
				"provider_id":    obj(v)["id"],
				"external_model": "model",
				"messages":       []any{M{"role": "user", "content": "ok"}},
			},
		}
		run := func(path string) string {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			rec := httptest.NewRecorder()
			_, e := s.chat(rec, httptest.NewRequestWithContext(ctx, "POST", "/", nil), "inference/chat-runs"+path, req)
			if e != nil && e != sent {
				t.Fatal(e)
			}
			return rec.Body.String()
		}
		run("")
		if mode == "cancel" {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("no request")
			}
			for i := 0; i < 100; i++ {
				s.mu.Lock()
				j := s.runs[mode]
				s.mu.Unlock()
				j.mu.Lock()
				n := len(j.events)
				j.mu.Unlock()
				if n > 0 {
					break
				}
				time.Sleep(time.Millisecond * 5)
			}
			run("/cancel/cancel")
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("upstream not cancelled")
			}
		}
		events := run("/" + mode + "/events")
		if events != run("/"+mode+"/events") || strings.Contains(events, "sensitive") ||
			mode == "fail" && !strings.Contains(events, "429") ||
			mode == "cancel" && (!strings.Contains(events, "cancelled") || !strings.Contains(events, "partial")) {
			t.Fatal(events)
		}
	}
}

func TestExternalTimerOwnership(t *testing.T) {
	s := testService(t)
	var hits atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path != "/responses" {
			t.Error("wrong path")
		}
		fmt.Fprint(w, `{"output":[{"content":[{"type":"output_text","text":"timer result"}]}]}`)
	}))
	defer h.Close()
	p, e := s.providers(
		httptest.NewRequest("POST", "/", nil),
		"",
		M{"provider_type": "custom", "api_type": "responses", "base_url": h.URL, "display_name": "timer"},
	)
	if e != nil {
		t.Fatal(e)
	}
	owner := false
	q := &taskScheduler{service: s, worker: "go", access: func() bool { return owner }}
	s.scheduler = q
	model := "external::" + str(obj(p), "id") + "::test%2Fmodel"
	task := taskAPI(
		t,
		s,
		"POST",
		"",
		M{
			"title":    "timer",
			"model":    model,
			"timezone": "UTC",
			"prompt":   "test",
			"notify":   "none",
			"schedule": M{"kind": "hourly", "hours": 1},
		},
		201,
	)
	if task["blockedReason"] != nil {
		t.Fatal(task)
	}
	if _, e = s.db.Exec("UPDATE scheduled_tasks SET next_run_at=?", now()-7200000); e != nil {
		t.Fatal(e)
	}
	if _, run, e := q.claim(now()); e != nil || run != nil {
		t.Fatal("claimed without owner", e)
	}
	owner = true
	task, run, e := q.claim(now())
	if e != nil || run == nil {
		t.Fatal("external task was not claimed by Go", e)
	}
	q.execute(task, run)
	if _, next, e := q.claim(now()); e != nil || next != nil {
		t.Fatal("duplicated missed occurrences", e)
	}
	result, e := one(s.db, "SELECT worker_id,status,model,thread_id FROM scheduled_task_runs")
	if e != nil || result["worker_id"] != "go" || result["status"] != "succeeded" || hits.Load() != 1 ||
		result["model"] != model {
		t.Fatal(e, result, hits.Load())
	}
	thread, e := one(s.db, threads+" WHERE id=?", result["thread_id"])
	if e != nil || thread["modelId"] != model {
		t.Fatal(thread, e)
	}
}
