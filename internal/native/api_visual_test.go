package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func mockVisualHost(t *testing.T) (*Service, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture scripts")
	}
	dir := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	t.Setenv("BQTRAIN_MEDIA_BIN", dir)
	// These scripts only copy a Go-generated PNG or emit a fixed test header.
	for name, script := range map[string]string{
		"sd-cli": `for last; do :; done
case "$last" in
*.avi) printf 'mock-avi' > "$last" ;;
*) /bin/cp "$(dirname "$0")/mock.png" "$last" ;;
esac`,
		"ffprobe": "exit 1",
		"ffmpeg": `for last; do :; done
printf '\000\000\000\030ftypisomtest' > "$last"`,
	} {
		if e := os.WriteFile(join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); e != nil {
			t.Fatal(e)
		}
		if mediaBinary(name) != join(dir, name) {
			t.Fatal("fixture binary not selected", name)
		}
	}
	if e := os.WriteFile(join(dir, "mock.png"), mediaFixture(t), 0600); e != nil {
		t.Fatal(e)
	}
	s := testService(t)
	s.training.device = "cpu"
	root := join(s.root, "models")
	if e := os.Mkdir(root, 0700); e != nil && !os.IsExist(e) {
		t.Fatal(e)
	}
	file := join(root, "sdxl-test.gguf")
	if e := os.WriteFile(file, []byte("GGUF"+strings.Repeat("x", 120)), 0600); e != nil {
		t.Fatal(e)
	}
	s.invalidate()
	return s, file
}
func visualRequest(t *testing.T, s *Service, method, path, key string, g apiGrant, m M, status int) M {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, strings.NewReader(encode(m)))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	s.serveAPI(w, r, g)
	if w.Code != status {
		t.Fatalf("%s %s status %d wanted %d: %.220s", method, path, w.Code, status, w.Body.String())
	}
	var out M
	if w.Header().Get("Content-Type") == "video/mp4" {
		return M{"file": w.Body.String()}
	}
	if e := json.Unmarshal(w.Body.Bytes(), &out); e != nil {
		t.Fatal(e)
	}
	if strings.Contains(w.Body.String(), s.root) {
		t.Fatal("path leaked")
	}
	return out
}
func TestVisualClientPolicy(t *testing.T) {
	s, path := mockVisualHost(t)
	const endpoint = "settings/client-access"
	policy := M{"origins": []string{}, "serve_media": true, "media_switch": true, "media_idle_seconds": 60}
	agentAPI(t, s, "PUT", endpoint, policy, 400)
	policy["confirm_media"] = true
	policy["media_idle_seconds"] = 59
	agentAPI(t, s, "PUT", endpoint, policy, 400)
	policy["media_idle_seconds"] = 60
	id, _ := visualPublicID("image", path)
	m := M{"model": id, "prompt": "blue circle", "n": 2, "size": "256x256"}
	g := apiGrant{key: []string{id}}
	visualRequest(t, s, "POST", imageAPIPath, "key", g, m, 404)
	agentAPI(t, s, "PUT", endpoint, policy, 200)
	for _, bad := range []apiGrant{{member: []string{"other/*"}}, {preview: true}, {resident: &server{}}} {
		visualRequest(t, s, "POST", imageAPIPath, "key", bad, m, 404)
	}
	visualRequest(t, s, "POST", imageAPIPath, "", g, m, 404)
	models := visualRequest(t, s, "GET", "/v1/models", "key", g, nil, 200)
	if !strings.Contains(encode(models), id) {
		t.Fatal("missing catalog model", models, id)
	}
	result := visualRequest(t, s, "POST", imageAPIPath, "key", g, m, 200)
	data := list(result["data"])
	if len(data) != 2 || str(obj(data[0]), "b64_json") != base64.StdEncoding.EncodeToString(mediaFixture(t)) {
		t.Fatal("image data", result)
	}
	if s.selectedMedia("image").id != "" || len(s.media.api.status()) != 1 {
		t.Fatal("private selection overwritten")
	}
	s.media.api.expire(time.Now().Add(61 * time.Second))
	if len(s.media.api.status()) != 0 {
		t.Fatal("stale selection")
	}
	// Editing also accepts multipart with raster data only.
	body := new(bytes.Buffer)
	form := multipart.NewWriter(body)
	form.WriteField("model", id)
	form.WriteField("n", "1")
	form.WriteField("prompt", "circle")
	file, e := form.CreateFormFile("image", "ignored.png")
	if e != nil {
		t.Fatal(e)
	}
	file.Write(mediaFixture(t))
	form.Close()
	r := httptest.NewRequest("POST", editAPIPath, body)
	r.Header.Set("Authorization", "Bearer key")
	r.Header.Set("Content-Type", form.FormDataContentType())
	w := httptest.NewRecorder()
	s.serveAPI(w, r, g)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "b64_json") {
		t.Fatal(w.Code, w.Body.String())
	}
	policy["media_switch"] = false
	agentAPI(t, s, "PUT", endpoint, policy, 200)
	visualRequest(t, s, "POST", imageAPIPath, "key", g, m, 404)
}
func TestVisualPayloadRestrictions(t *testing.T) {
	for _, bad := range []M{
		{"provider_id": "p"}, {"image": "https://example.org/image.png"}, {"model": "/tmp/local.gguf"}, {"model": "x/*"}, {"model_path": "file"}, {"prompt": "<lora:path>"}, {"size": "2097152x1024"}, {"n": float64(5)}, {"output_format": "html"}, {"seconds": float64(10)}, {"n": "1"}, {"init_image": "file"}, {"strength": -1.0}, {"response_format": "url"},
	} {
		if bad["prompt"] == nil {
			bad["prompt"] = "x"
		}
		if bad["model"] == nil {
			bad["model"] = "m"
		}
		if _, e := visualPayload(imageAPIPath, bad); e == nil {
			t.Fatal("bad parameters accepted", bad)
		}
	}
}
func TestVisualVideoScope(t *testing.T) {
	s, path := mockVisualHost(t)
	s.media.mu.Lock()
	s.media.models["video"] = mediaModel{exe: "sd-cli", id: "owner/clip", path: path, args: []string{"--model", path}}
	s.media.mu.Unlock()
	agentAPI(
		t,
		s,
		"PUT",
		"settings/client-access",
		M{"origins": []string{}, "serve_media": true, "confirm_media": true},
		200,
	)
	g := apiGrant{member: []string{"owner/*"}}
	m := M{"model": "owner/clip", "prompt": "test", "seconds": "4", "size": "256x256"}
	job := visualRequest(t, s, "POST", videoAPIPath, "one", g, m, 200)
	if job["status"] != "queued" || job["seconds"] != "4" {
		t.Fatal(job)
	}
	uri := videoAPIPath + "/" + str(job, "id")
	visualRequest(t, s, "GET", uri, "two", g, nil, 404)
	visualRequest(t, s, "DELETE", uri, "two", g, nil, 404)
	visualRequest(t, s, "GET", uri, "one", apiGrant{key: []string{"blocked"}}, nil, 404)
	deadline := time.Now().Add(5 * time.Second)
	for job["status"] != "completed" {
		job = visualRequest(t, s, "GET", uri, "one", g, nil, 200)
		if job["status"] == "failed" || time.Now().After(deadline) {
			t.Fatal(job)
		}
		time.Sleep(5 * time.Millisecond)
	}
	entries := visualRequest(t, s, "GET", videoAPIPath, "one", g, nil, 200)
	if len(list(entries["data"])) != 1 {
		t.Fatal(entries)
	}
	visualRequest(t, s, "GET", uri+"/content", "two", g, nil, 404)
	if !strings.Contains(str(visualRequest(t, s, "GET", uri+"/content", "one", g, nil, 200), "file"), "ftyp") {
		t.Fatal("video content")
	}
	visualRequest(t, s, "DELETE", uri, "one", g, nil, 200)
	visualRequest(t, s, "GET", uri+"/content", "one", g, nil, 404)
}
func TestVisualReleaseOnlyIdle(t *testing.T) {
	s := testService(t)
	live, stop := context.WithCancel(t.Context())
	defer stop()
	retired, cancel := context.WithCancel(t.Context())
	defer cancel()
	busy := &server{id: "busy", cancel: stop, apiLoaded: true}
	free := &server{id: "idle", cancel: cancel, apiLoaded: true}
	manual := &server{id: "manual", cancel: stop}
	for _, v := range []*server{busy, free, manual} {
		v.done = make(chan struct{})
		close(v.done)
	}
	s.mu.Lock()
	s.models = []*server{free, busy, manual}
	s.active["active"] = &generation{srv: busy, cancel: stop}
	s.idleAPIOnly = true
	s.mu.Unlock()
	if e := s.yieldChatForMedia(t.Context()); e != nil || live.Err() != nil || retired.Err() != nil {
		t.Fatal("unexpected preemption")
	}
	s.media.api.configure(M{"release_chat_for_media": true})
	if e := s.yieldChatForMedia(t.Context()); e != nil || live.Err() != nil || retired.Err() == nil {
		t.Fatal("bad selection", e)
	}
}
