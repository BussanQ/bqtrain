package native

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestMagpieBailianImage(t *testing.T) {
	s := testService(t)
	png := "data:image/png;base64," + base64.StdEncoding.EncodeToString(mediaFixture(t))
	var posts atomic.Int32
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" && r.URL.Path == "/" {
			if r.Header.Get("X-Extra") != "" || r.Header.Get("Authorization") != "" {
				t.Error("headers escaped provider path")
			}
			fmt.Fprint(w, `{"name":"magpie","apis":["/v1/magpie/native/{provider}/{path}"]}`)
			return
		}
		posts.Add(1)
		if r.Method != "POST" || r.URL.Path != "/v1/magpie/native/bailian/api/v1/services/aigc/multimodal-generation/generation" ||
			r.Header.Get("X-Extra") != "test" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("unexpected path or headers", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var body M
		if json.NewDecoder(r.Body).Decode(&body) != nil || body["model"] != "qwen-image-3.0-pro" || len(body) != 3 {
			t.Error("unexpected model or fields")
			return
		}
		params := obj(body["parameters"])
		if params["response_format"] != "b64_json" || params["size"] != "1024*1024" || num(params, "n") != 1 {
			t.Error(params)
		}
		messages := list(obj(body["input"])["messages"])
		if len(messages) != 1 || obj(messages[0])["role"] != "user" {
			t.Error("expected a user message")
			return
		}
		parts := list(obj(messages[0])["content"])
		if len(parts) == 0 {
			t.Error("missing prompt")
			return
		}
		switch obj(parts[len(parts)-1])["text"] {
		case "draw":
			if len(parts) != 1 {
				t.Error("unexpected references")
			}
		case "edit":
			if len(parts) != 2 || obj(parts[0])["image"] != png {
				t.Error("missing reference image")
			}
		case "fail":
			http.Error(w, `{"error":{"message":"private data: unsupported protocol scheme"}}`, 502)
			return
		default:
			t.Error("unexpected prompt")
		}
		fmt.Fprintf(w, `{"output":{"choices":[{"message":{"content":[{"text":"result"},{"image":%q}]}}]}}`, png)
	})
	mediaResponse(t, s, "PUT", "/api/providers/"+provider, M{"extra_headers": M{"X-Extra": "test"}, "api_type": "responses"})
	req := M{"model": "bailian/qwen-image-3.0-pro", "prompt": "draw", "provider_id": provider, "width": 1024, "height": 1024}
	generate := imageAPI + "generate"
	result := mediaResponse(t, s, "POST", generate, req)
	records := list(result["images"])
	if len(records) != 1 || obj(records[0])["model"] != req["model"] {
		t.Fatal(result)
	}
	req["prompt"] = "edit"
	req["init_image"] = png
	mediaResponse(t, s, "POST", generate, req)
	delete(req, "init_image")
	req["prompt"] = "fail"
	rec := mediaCall(t, s, "POST", generate, req, 502)
	if strings.Contains(rec.Body.String(), "private") || !strings.Contains(rec.Body.String(), "上游地址") {
		t.Fatal(rec.Body.String())
	}
	jobs := list(mediaResponse(t, s, "GET", imageAPI+"queue", nil)["jobs"])
	if len(jobs) == 0 || !strings.Contains(str(obj(jobs[0]), "error"), "HTTP 502") {
		t.Fatal("queue lost upstream status")
	}
	req["batch_size"] = 7
	mediaCall(t, s, "POST", generate, req, 400)
	if posts.Load() != 3 {
		t.Fatal("unexpected re-submission", posts.Load())
	}
}

func TestNonMagpieBailianImage(t *testing.T) {
	s := testService(t)
	png := base64.StdEncoding.EncodeToString(mediaFixture(t))
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.NotFound(w, r)
			return
		}
		var m M
		if r.URL.Path != "/v1/images/generations" || json.NewDecoder(r.Body).Decode(&m) != nil || m["model"] != "bailian/qwen-image-3.0-pro" || m["size"] != "1024x1024" {
			t.Error("non-Magpie route changed")
		}
		fmt.Fprintf(w, `{"data":[{"b64_json":%q}]}`, png)
	})
	mediaResponse(t, s, "POST", imageAPI+"generate", M{"model": "bailian/qwen-image-3.0-pro", "prompt": "draw", "provider_id": provider, "width": 1024, "height": 1024})
}
