package native

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestTrainingShare(t *testing.T) {
	s := testService(t)
	_, e := s.db.Exec(
		`INSERT INTO bq_train_runs(id,media,started,record,config) VALUES('job',0,1,?,?)`,
		encode(
			M{
				"status":        "completed",
				"total_steps":   10,
				"model_name":    "private-name",
				"error_message": "private-error",
				"output_dir":    "private-dir",
			},
		),
		encode(M{"prompt": "private-prompt"}),
	)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.db.Exec(`INSERT INTO bq_train_metrics VALUES('job',3,'{"loss":0.0725,"step":3,"learning_rate":0.0003}')`); e != nil {
		t.Fatal(e)
	}
	const origin = "https://workbench.example.org"
	call := func(method string, m M, wantErr bool) M {
		t.Helper()
		v, e := s.PreviewLinks(httptest.NewRequest(method, "/", nil), m, origin)
		if (e != nil) != wantErr {
			t.Fatalf("%v: %v", m, e)
		}
		return v
	}
	view := func(v M, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", str(v, "url")+"?path=/private", nil)
		w := httptest.NewRecorder()
		s.ServePreview(w, r, strings.TrimPrefix(r.URL.Path, "/preview/"))
		if w.Code != want || strings.Contains(w.Body.String(), "private") ||
			want == 200 && !strings.Contains(w.Body.String(), "0.0725") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	opts := M{"run": "job", "hours": 1}
	call("POST", opts, true)
	call("PUT", M{"enabled": true}, false)
	call("POST", M{"run": "job", "sample": "../private.png", "hours": 1}, true)
	first := call("POST", opts, false)
	second := call("POST", opts, false)
	view(first, 200)
	view(second, 200)
	call("DELETE", M{"id": first["id"]}, false)
	view(first, 404)
	view(second, 200)
	call("PUT", M{"enabled": false}, false)
	call("PUT", M{"enabled": true}, false)
	view(second, 404)
	last := call("POST", opts, false)
	if _, e = s.db.Exec("UPDATE bq_previews SET expires=0"); e != nil {
		t.Fatal(e)
	}
	view(last, 404)
}

func TestRemoteChatNoTools(t *testing.T) {
	s := testService(t)
	for _, path := range []string{"inference/load", "settings/native-runtime", "chat/projects/id/files", "scheduled-tasks", "mcp/servers/", "auth/accounts"} {
		r := httptest.NewRequest("POST", "/api/"+path, strings.NewReader("{}"))
		w := httptest.NewRecorder()
		s.RestrictedRequest(w, r)
		if w.Code != 403 {
			t.Fatalf("%s got %d", path, w.Code)
		}
	}
	req := httptest.NewRequest(
		"POST",
		"/api/inference/chat/completions",
		strings.NewReader(`{"enable_tools":true,"model":"test","messages":[{"role":"user","content":"hello"}]}`),
	)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.RestrictedRequest(w, req)
	if w.Code != 400 || !strings.Contains(w.Body.String(), noAccess.Error()) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSharedModelPreview(t *testing.T) {
	s := testService(t)
	out := t.TempDir()
	for name, data := range map[string]string{trainingMarker: "r", "config.json": "{}", "model.safetensors": "test"} {
		if err := os.WriteFile(join(out, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"model":"private","choices":[{"message":{"role":"assistant","content":"it works"}}]}`)
	}))
	defer engine.Close()
	s.mu.Lock()
	s.models = []*server{{base: engine.URL, id: out, file: out, alias: "private"}}
	s.mu.Unlock()
	_, e := s.db.Exec(
		"INSERT INTO bq_train_runs(id,media,started,record,config) VALUES('r',0,1,?,'{}')",
		encode(M{"id": "r", "status": "completed", "output_dir": out}),
	)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.set("bq_preview_sharing", true); e != nil {
		t.Fatal(e)
	}
	link, e := s.PreviewLinks(
		httptest.NewRequest("POST", "/", nil),
		M{"run": "r", "mode": "chat", "hours": 1},
		"https://host",
	)
	if e != nil {
		t.Fatal(e)
	}
	token := strings.TrimPrefix(str(link, "url"), "https://host/preview/")
	for _, test := range []struct {
		path, method, body string
		want               int
	}{
		{"", "GET", "", 200},
		{"/v1/models", "GET", "", 200},
		{"/v1/chat/completions", "POST", `{"model":"preview","messages":[{"role":"user","content":"question"}]}`, 200},
		{"/v1/chat/completions", "POST", `{"model":"other","messages":[{"role":"user","content":"question"}]}`, 400},
		{"/v1/chat/completions", "POST", `{"model":"preview","tools":[],"messages":[{"role":"user","content":"question"}]}`, 400},
		{"/v1/embeddings", "POST", "{}", 404},
	} {
		r := httptest.NewRequest(test.method, str(link, "url")+test.path, strings.NewReader(test.body))
		w := httptest.NewRecorder()
		s.ServePreview(w, r, token+test.path)
		if w.Code != test.want || strings.Contains(w.Body.String(), out) || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("unexpected response %d %.160s", w.Code, w.Body.String())
		}
	}
}
