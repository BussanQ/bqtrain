package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

const msCatalog = "/api/hub/modelscope/api/models"

func modelScopeApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	a := localApp(t, t.TempDir(), studio.Config{})
	call(t, a, "/api/settings/hub/source", "PUT", data{"source": "modelscope"})
	if !strings.Contains(call(t, a, "/api/health", "GET", nil), `"hub_source":"modelscope"`) {
		t.Fatal("wrong hub source")
	}
	return a
}

func TestNativePublicModelScope(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PUBLIC_MS") != "1" {
		t.Skip("requires public ModelScope metadata access")
	}
	t.Setenv("PATH", t.TempDir())
	a := modelScopeApp(t)
	for _, check := range []struct{ path, want string }{
		{msCatalog + "?search=Qwen2.5-0.5B-Instruct&author=Qwen&limit=50&full=true&sort=downloads&direction=-1&p=1", "Qwen/Qwen2.5-0.5B-Instruct"},
		{msCatalog + "/Qwen/Qwen2.5-0.5B-Instruct?blobs=true", "model.safetensors"},
		{msCatalog + "?limit=50&full=true&sort=downloads&direction=-1&p=2", `"modelId"`},
		{"/api/hub/gguf-variants?repo_id=Qwen/Qwen2.5-0.5B-Instruct-GGUF", "Q4_K_M"},
		{"/api/hub/modelscope/api/datasets?search=alpaca-gpt4-data-zh&limit=50&p=1", "AI-ModelScope/alpaca-gpt4-data-zh"},
		{"/api/hub/modelscope/api/datasets/AI-ModelScope/alpaca-gpt4-data-zh?blobs=true", `"rfilename"`},
	} {
		raw := call(t, a, check.path, "GET", nil)
		if !strings.Contains(raw, check.want) {
			t.Fatalf("%s bad ModelScope result: %.160s", check.path, raw)
		}
		t.Logf("%s → %d bytes", check.path, len(raw))
	}
	if a.State().PID != 0 {
		t.Fatal("Studio was launched")
	}
}

type scopeTransport func(*http.Request) (*http.Response, error)

func (f scopeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

const scopeHash = "186d8559ad54c32cf47dc3a8225f993742c507b8"
const scopeRepo = "Demo/Result-GGUF"
const scopeItem = `{"id":"Demo/Result-GGUF","created_at":"2026-01-01","params":1000,"tags":["model_type:qwen2","task:text-generation","library:gguf","license:mit","custom_tag:chat"],"gated":true}`

// Exercise the real desktop gateway, replacing only outbound ModelScope HTTP.
// The local workspace contains no installed Studio or user credentials.
func scopeFixture(t *testing.T) (*App, *atomic.Int32, chan string) {
	t.Helper()
	base := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = base })
	a := modelScopeApp(t)
	var calls atomic.Int32
	wait := make(chan string, 2)
	http.DefaultTransport = scopeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "127.0.0.1" {
			return base.RoundTrip(r)
		}
		calls.Add(1)
		if r.URL.Scheme != "https" || r.URL.Host != "www.modelscope.cn" || r.Method != "GET" || r.URL.User != nil || r.Header.Get("Authorization")+r.Header.Get("Cookie")+r.Header.Get("X-HF-Token")+r.Header.Get("X-Unsloth-HF-Token") != "" || strings.Contains(r.URL.RawQuery, "fixture-secret") {
			t.Errorf("unsafe outbound request to %s", r.URL.Host)
			return nil, errors.New("unsafe request")
		}
		rec := httptest.NewRecorder()
		q, path := r.URL.Query(), r.URL.Path
		switch path {
		case "/openapi/v1/models":
			if q.Get("page_size") != "50" || q.Get("page_number") == "" || q.Has("p") || q.Has("filter") || q.Has("pipeline_tag") {
				t.Error(q)
			}
			item, total := scopeItem, 51
			if q.Get("page_number") == "2" {
				item = `{"id":"Demo/Last","created_at":"2026-02-01","tags":["library:transformer","library:safetensors"],"params":2000,"tasks":["text-generation"]}`
			}
			switch q.Get("search") {
			case "filtered":
				if q.Get("sort") != "likes" || q.Get("author") != "A & B" {
					t.Error(q)
				}
				if q.Get("page_number") != "3" {
					item = `{"id":"Demo/Skipped"}`
				}
				total = 200
			case "fixture":
				if q.Get("sort") != "downloads" {
					t.Error(q)
				}
				if q.Get("page_number") == "1" {
					item = `{"id":"Demo/First"}`
				} else {
					item = scopeItem
				}
			case "latest":
				if q.Get("sort") != "last_modified" {
					t.Error(q)
				}
			case "fail":
				http.Error(rec, "<html>fixture-secret</html>", 429)
				return rec.Result(), nil
			case "offline":
				return nil, errors.New("fixture-secret")
			case "cancel":
				wait <- "started"
				<-r.Context().Done()
				wait <- "cancelled"
				return nil, r.Context().Err()
			case "redirect":
				http.Redirect(rec, r, "https://untrusted.invalid/fixture-secret", 302)
				return rec.Result(), nil
			case "bad":
				fmt.Fprint(rec, `{"success":false,"message":"fixture-secret"}`)
				return rec.Result(), nil
			case "html":
				fmt.Fprint(rec, "<html>fixture-secret</html>")
				return rec.Result(), nil
			}
			fmt.Fprintf(rec, `{"success":true,"data":{"models":[%s],"total_count":%d}}`, item, total)
		case "/openapi/v1/datasets":
			fmt.Fprint(rec, `{"data":{"datasets":[{"id":"Demo/Data","display_name":"Example"}],"total_count":1}}`)
		case "/openapi/v1/datasets/Demo/Data":
			fmt.Fprint(rec, `{"data":{"id":"Demo/Data","display_name":"Example"}}`)
		case "/openapi/v1/models/" + scopeRepo, "/openapi/v1/models/AI-ModelScope/t5-small":
			fmt.Fprintf(rec, `{"success":true,"data":%s}`, scopeItem)
		case "/" + scopeRepo + ".git/info/refs", "/Demo/MLX.git/info/refs", "/datasets/Demo/Data.git/info/refs":
			if q.Get("service") != "git-upload-pack" {
				t.Error(q)
			}
			fmt.Fprint(rec, "001e# service=git-upload-pack\n00000038"+scopeHash+" HEAD\x00side-band\n0000")
		case "/api/v1/models/" + scopeRepo + "/repo/files":
			if q.Get("Revision") != scopeHash || q.Get("Recursive") != "true" {
				t.Error(q)
			}
			fmt.Fprintf(rec, `{"Code":200,"Data":{"Files":[{"Type":"tree","Path":"sub"},{"Path":"sub/tiny-Q4_K_M.gguf","Size":4567,"Sha256":"%s","IsLFS":true},{"Path":"mmproj-F16.gguf","Size":100}]}}`, strings.Repeat("1", 64))
		case "/api/v1/models/Demo/MLX/repo/files":
			fmt.Fprint(rec, `{"Data":{"Files":[{"Path":"4-bit/config.json","Size":5},{"Path":"4-bit/model.safetensors","Size":30}]}}`)
		case "/api/v1/datasets/Demo/Data/repo/tree":
			if q.Get("PageNumber") != "1" || q.Get("PageSize") != "500" || q.Get("Revision") != scopeHash {
				t.Error(q)
			}
			fmt.Fprint(rec, `{"Data":{"Files":[{"Path":"dataset_infos.json"},{"Path":"train.json","Size":500}]}}`)
		case "/openapi/v1/models/No/Repo":
			http.Error(rec, "fixture-secret", 404)
		default:
			t.Errorf("unexpected path %s", path)
			rec.WriteHeader(500)
		}
		return rec.Result(), nil
	})
	return a, &calls, wait
}

func TestNativeModelScopeCatalog(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	a, calls, wait := scopeFixture(t)
	base := a.State().Base
	req, _ := http.NewRequest("GET", base+msCatalog+"?p=1&limit=50&sort=likes&search=filtered&author=A+%26+B&filter=gguf&filter=chat&pipeline_tag=text-generation&token=fixture-secret", nil)
	req.Header.Set("X-HF-Token", "fixture-secret")
	req.Header.Set("Origin", "http://127.0.0.1:5173")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(res.Body)
	res.Body.Close()
	link := res.Header.Get("Link")
	if res.StatusCode != 200 || !strings.Contains(link, "p=4") || strings.Contains(link, "fixture-secret") || !strings.Contains(string(raw), `"architecture":"qwen2"`) || !strings.Contains(string(raw), `"gated":"manual"`) || calls.Load() != 3 {
		t.Fatalf("%d %s %s", res.StatusCode, link, raw)
	}
	var newest []data
	if json.Unmarshal([]byte(call(t, a, msCatalog+"?sort=createdAt", "GET", nil)), &newest) != nil || len(newest) != 2 || newest[0]["id"] != "Demo/Last" || newest[0]["library_name"] != "transformers" {
		t.Fatal(newest)
	}
	const datasets = "/api/hub/modelscope/api/datasets"
	for path, want := range map[string]string{
		msCatalog: scopeRepo,
		msCatalog + "?sort=lastModified&search=latest": scopeRepo,
		msCatalog + "/" + scopeRepo + "?blobs=true":    `"pointerSize":134`,
		msCatalog + "/google-t5/t5-small?expand=tags":  "google-t5/t5-small",
		datasets:                           `"pretty_name":"Example"`,
		datasets + "/Demo/Data?blobs=true": "train.json",
		"/api/hub/gguf-variants?repo_id=" + scopeRepo: `"download_size_bytes":4667`,
		"/api/hub/gguf-variants?repo_id=Demo/MLX":     `"variant_format":"mlx"`,
	} {
		got := call(t, a, path, "GET", nil)
		if !strings.Contains(got, want) || strings.Contains(got, "dataset_infos.json") {
			t.Fatal(path, got)
		}
	}
	beforeDetail := calls.Load()
	call(t, a, msCatalog+"/"+scopeRepo+"?blobs=true", "GET", nil)
	call(t, a, "/api/hub/gguf-variants?repo_id="+scopeRepo, "GET", nil)
	if calls.Load()-beforeDetail != 3 {
		t.Fatal("detail and variants should share one HEAD and file listing")
	}
	for p, want := range map[string]string{"?search=fail": "HTTP 429", "?search=redirect": "HTTP 302", "?search=bad": "未能完成", "?search=html": "数据无效", "?search=offline": "无法连接", "/No/Repo": "未找到"} {
		code, got := requestLocal(base, msCatalog+p, "GET", nil, false)
		if code != 502 && code != 404 || strings.Contains(got, "fixture-secret") || !strings.Contains(got, want) {
			t.Fatal(p, code, got)
		}
	}
	before := calls.Load()
	for _, path := range []string{msCatalog + "?p=1000000000000", msCatalog + "/invalid", msCatalog + "/a/b/tree/main", msCatalog + "/a/a..b", msCatalog + "/https:%2Fevil.invalid", datasets + "x"} {
		if code, _ := requestLocal(base, path, "GET", nil, false); code < 400 {
			t.Fatal(path)
		}
	}
	if code, _ := requestLocal(base, msCatalog, "POST", data{}, false); code < 400 || calls.Load() != before {
		t.Fatal("unsupported requests reached provider")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req, _ = http.NewRequestWithContext(ctx, "GET", base+msCatalog+"?search=cancel", nil)
	go func() {
		if res, err := http.DefaultClient.Do(req); err == nil {
			res.Body.Close()
		}
	}()
	for _, expected := range []string{"started", "cancelled"} {
		select {
		case got := <-wait:
			if got != expected {
				t.Fatal(got)
			}
			cancel()
		case <-time.After(2 * time.Second):
			t.Fatal(expected)
		}
	}
	call(t, a, "/api/settings/hub/source", "PUT", data{"source": "huggingface"})
	if !strings.Contains(call(t, a, "/api/health", "GET", nil), "/api/hub/proxy/native") || a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal("hub selection or Studio state changed")
	}
}

func TestNativeModelScopeBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires browser and frontend build")
	}
	a, calls, _ := scopeFixture(t)
	hf := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			fmt.Fprint(w, `[{"id":"HF/Mirror"}]`)
		case "/api/models/HF/Mirror":
			fmt.Fprint(w, `{"id":"HF/Mirror","siblings":[{"rfilename":"config.json"}]}`)
		default:
			t.Errorf("unexpected HF path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer hf.Close()
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": hf.URL})
	browserFixture(t, a, "modelscope")
	if calls.Load() < 8 {
		t.Fatal("ModelScope bypassed gateway")
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal("unexpected Studio launch")
	}
}

func TestNativeModelScopeRequiresOwner(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	auth := filepath.Join(root, "studio", "auth")
	if err := os.MkdirAll(auth, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(auth, "auth.db"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	a := localApp(t, root, studio.Config{})
	if code, raw := requestLocal(a.State().Base, msCatalog, "GET", nil, false); code != 401 || !strings.Contains(raw, "登录") || a.State().PID != 0 {
		t.Fatal(code, raw)
	}
}
