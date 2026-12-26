package native

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/parquet-go/parquet-go"
)

func datasetService(t *testing.T) *Service {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	for _, env := range []string{"HF_HUB_CACHE", "HF_DATASETS_CACHE", "HF_HOME", "XDG_CACHE_HOME"} {
		t.Setenv(env, "")
	}
	return testService(t)
}

func datasetRequest(t *testing.T, s *Service, r *http.Request, status int) M {
	t.Helper()
	w := httptest.NewRecorder()
	if !s.Handle(w, r, nil, 0) || w.Code != status {
		t.Fatalf("%s %s: status %d, want %d. Body %s", r.Method, r.URL.String(), w.Code, status, w.Body.String())
	}
	var v M
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("not JSON on %s: %s", r.URL, w.Body.String())
	}
	return v
}

func datasetCall(t *testing.T, s *Service, method, api string, body M, status int) M {
	t.Helper()
	payload := ""
	if body != nil {
		payload = encode(body)
	}
	r := httptest.NewRequest(method, "/api/hub/datasets/"+api, strings.NewReader(payload))
	r.Header.Set("Content-Type", "application/json")
	return datasetRequest(t, s, r, status)
}

func datasetPost(t *testing.T, s *Service, name string, content []byte, fields map[string]string, status int) string {
	t.Helper()
	var buf bytes.Buffer
	multi := multipart.NewWriter(&buf)
	f, err := multi.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(content); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields {
		if err := multi.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err = multi.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/hub/datasets/upload", &buf)
	r.Header.Set("Content-Type", multi.FormDataContentType())
	result := datasetRequest(t, s, r, status)
	return str(result, "stored_path")
}

func TestDatasetUploadLifecycle(t *testing.T) {
	s := datasetService(t)
	content := []byte("{\"question\":\"你是谁？\",\"answer\":\"姓名\"}\n{\"question\":\"a\",\"answer\":\"b\",\"source\":\"demo\"}\n")
	path := datasetPost(t, s, "例子.JSONL", content, nil, 200)
	if path == "" || filepath.Dir(path) != s.datasetUploadDir() || !strings.HasSuffix(path, "例子.jsonl") {
		t.Fatal(path)
	}
	if same := datasetPost(t, s, "例子.JSONL", content, nil, 200); same != path {
		t.Fatalf("consecutive upload stored twice: %s %s", path, same)
	}
	local := list(datasetCall(t, s, "GET", "local", nil, 200)["datasets"])
	if len(local) != 1 || obj(local[0])["label"] != "例子.jsonl" || num(obj(local[0]), "rows") != 2 {
		t.Fatal(local)
	}
	info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": path}, 200)
	if info["detected_format"] != "custom_heuristic" || obj(info["suggested_mapping"])["question"] != "user" || obj(info["suggested_mapping"])["answer"] != "assistant" || num(info, "total_rows") != 2 || encode(info["columns"]) != "[\"question\",\"answer\",\"source\"]" {
		t.Fatal(info)
	}
	rows, columns, err := s.datasetSeed(t.Context(), path, "", "", 0)
	if err != nil || len(rows) != 2 || !slices.Equal(columns, []string{"question", "answer", "source"}) || rows[1]["source"] != "demo" {
		t.Fatal(rows, columns, err)
	}
	datasetCall(t, s, "DELETE", "local/upload", M{"id": "../" + filepath.Base(path)}, 400)
	datasetCall(t, s, "DELETE", "local/upload", M{"id": filepath.Base(path)}, 200)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("file still exists", err)
	}
	if len(list(datasetCall(t, s, "GET", "local", nil, 200)["datasets"])) != 0 {
		t.Fatal("stale local items")
	}
}

func TestDatasetDelimitedAndColumnar(t *testing.T) {
	s := datasetService(t)
	csv := datasetPost(t, s, "test.csv", []byte("\uFEFFsep=;\r\ninstruction;input;output\n\"甲;乙\";\"换\n行\";三\n问题;介绍\n"), map[string]string{"csv_delimiter": ";"}, 200)
	info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": csv}, 200)
	if info["detected_format"] != "alpaca" || obj(list(info["preview_samples"])[0])["input"] != "换\n行" {
		t.Fatal(info)
	}
	raw, err := os.ReadFile(csv)
	if err != nil || !bytes.HasPrefix(raw, []byte("instruction,input,output\n")) || !bytes.HasSuffix(raw, []byte("问题,介绍,\n")) {
		t.Fatal(string(raw), err)
	}
	col := map[string]string{"json_columns": "true"}
	p := datasetPost(t, s, "表.json", []byte(`{"text":{"2":"二","1":"一"},"idx":{"1":9007199254740993,"2":2}}`), col, 200)
	if !strings.HasSuffix(p, ".jsonl") {
		t.Fatal(p)
	}
	rows, cols, err := s.datasetSeed(t.Context(), p, "", "", 0)
	if err != nil || len(rows) != 2 || rows[0]["text"] != "二" || num(rows[0], "idx") != 2 ||
		!slices.Equal(cols, []string{"text", "idx"}) || rows[1]["idx"] != int64(9007199254740993) {
		t.Fatal(rows, err)
	}
	for _, bad := range []string{`{"a":{"0":1},"b":{"1":1}}`, `{"a":{"a":1,"a":2}}`, `[{}]`} {
		datasetPost(t, s, "invalid.json", []byte(bad), col, 400)
	}
	for _, bad := range []string{`[{}]`, `[{"a":1}`, `{"a":1} !`, `{"a":1,"a":2}`, `[]`, `{"x":`} {
		datasetPost(t, s, "invalid.json", []byte(bad), nil, 400)
	}
	datasetPost(t, s, "invalid.jsonl", []byte(""), nil, 400)
	datasetPost(t, s, "invalid.bin", []byte("xx"), nil, 400)
	datasetPost(t, s, "invalid.parquet", []byte("PAR1"), nil, 400)
	if err := s.set("max_upload_size_mb", 1); err != nil {
		t.Fatal(err)
	}
	datasetPost(t, s, "huge.jsonl", bytes.Repeat([]byte("a"), 1<<20+1), nil, 413)
	entries, err := os.ReadDir(s.datasetUploadDir())
	if err != nil || len(entries) != 2 {
		t.Fatal("temporary files after errors", entries, err)
	}
}

func TestDatasetParquetAndRecipeHandoff(t *testing.T) {
	s := datasetService(t)
	type msg struct {
		Role    string `parquet:"role"`
		Content string `parquet:"content"`
	}
	type sample struct {
		Messages []msg `parquet:"messages,list"`
		Train    bool  `parquet:"train"`
	}
	dir := join(s.recipeDatasetsDir(), "recipe_demo", "parquet-files")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := join(dir, "part-001.parquet")
	if err := parquet.WriteFile(path, []sample{{[]msg{{"user", "测试"}, {"assistant", "回答"}}, true}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(dir, "..", "metadata.json"), []byte(`{"name":"会话示例","actual_num_records":1,"columns":["messages","train"]}`), 0600); err != nil {
		t.Fatal(err)
	}
	items := list(datasetCall(t, s, "GET", "local", nil, 200)["datasets"])
	if len(items) != 1 || obj(items[0])["label"] != "会话示例" || obj(items[0])["path"] != dir || num(obj(items[0]), "rows") != 1 {
		t.Fatal(items)
	}
	rows, cols, err := s.datasetSeed(t.Context(), dir+"/*.parquet", "", "", 1)
	if err != nil || len(rows) != 1 || !slices.Contains(cols, "messages") || rows[0]["train"] != true {
		t.Fatal(rows, cols, err)
	}
	messages := list(rows[0]["messages"])
	if len(messages) != 2 || obj(messages[0])["role"] != "user" || obj(messages[1])["content"] != "回答" {
		t.Fatalf("message shape: %#v", rows)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	upload := datasetPost(t, s, "会话.parquet", content, nil, 200)
	for _, name := range []string{dir, filepath.Dir(dir), upload} {
		info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": name}, 200)
		if info["detected_format"] != "chatml" || info["chat_column"] != "messages" || num(info, "total_rows") != 1 {
			t.Fatal(info)
		}
	}
}

func TestDatasetLocalBoundary(t *testing.T) {
	s := datasetService(t)
	selected := join(t.TempDir(), "picked.json")
	if err := os.WriteFile(selected, []byte(`[{"text":"hello"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	preview := func(path string, status int) M {
		return datasetCall(t, s, "POST", "check-format", M{"dataset_name": path}, status)
	}
	preview(selected, 400)
	s.AllowDatasetFile(selected)
	if info := preview(selected, 200); info["detected_format"] != "raw" {
		t.Fatal(info)
	}
	if err := os.Rename(selected, selected+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(selected, []byte(`{"text":"replaced"}`), 0600); err != nil {
		t.Fatal(err)
	}
	preview(selected, 400)
	if err := os.MkdirAll(s.datasetUploadDir(), 0700); err != nil {
		t.Fatal(err)
	}
	link := join(s.datasetUploadDir(), "link.json")
	if err := os.Symlink(selected, link); err != nil {
		t.Skip(err)
	}
	preview(link, 400)
	datasetCall(t, s, "DELETE", "local/upload", M{"id": "link.json"}, 400)
	s.OwnerActive = func() bool { return false }
	datasetCall(t, s, "GET", "local", nil, 403)
}

func TestDatasetFormatsAndAssist(t *testing.T) {
	s := datasetService(t)
	for _, tc := range []struct {
		data, want string
		vision     bool
	}{
		{`[{"conversations":[{"from":"human","value":"你好"}]}]`, "sharegpt", false},
		{`[{"text":"录音","audio":"test.wav","speaker_id":"A"}]`, "audio", false},
		{`[{"caption":"猫","image":"cat.jpg"}]`, "simple_image_text", true},
		{`[{"messages":[{"role":"user","content":[{"type":"text","text":"猫"},{"type":"image_url","image_url":{"url":"image.jpg"}}]}]}]`, "vlm_messages", false},
		{`[{"input_ids":[1,2,3],"labels":[1,2,3]}]`, "pretokenized", false},
		{`{"a":"q","b":"a"}`, "unknown", false},
	} {
		path := datasetPost(t, s, "input.json", []byte(tc.data), nil, 200)
		info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": path, "is_vlm": tc.vision}, 200)
		if str(info, "detected_format") != tc.want {
			t.Errorf("%s got %v", tc.data, info)
		}
	}
	suggestion := M{"columns": []string{"question", "answer"}, "samples": []M{{"question": "q", "answer": "a"}}}
	if out := datasetCall(t, s, "POST", "ai-assist-mapping", suggestion, 200); out["success"] != true || out["warning"] == nil {
		t.Fatal(out)
	}
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request M
		if r.URL.Path != "/v1/chat/completions" || json.NewDecoder(r.Body).Decode(&request) != nil || request["stream"] != false || request["tools"] != nil {
			t.Error(request)
		}
		respond(w, 200, M{"choices": []M{{"message": M{"content": `{"a":"user","b":"assistant","s":"system"}`}}}})
	}))
	defer h.Close()
	s.mu.Lock()
	s.models = []*server{{base: h.URL, id: "helper", alias: "helper"}}
	s.mu.Unlock()
	out := datasetCall(t, s, "POST", "ai-assist-mapping", M{"columns": []string{"a", "b"}}, 200)
	if encode(out["suggested_mapping"]) != `{"a":"user","b":"assistant"}` {
		t.Fatal(out)
	}
}
