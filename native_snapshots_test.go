package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

const qwenSnapshot = "Qwen/Qwen3.5-0.8B"

type snapshotFixture struct {
	files                    map[string]map[string]string
	paused, resumed, browser atomic.Bool
}

func setupSnapshot(t *testing.T, source string) (*App, *snapshotFixture, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("HF_HUB_CACHE", filepath.Join(home, ".cache/huggingface/hub"))
	t.Setenv("OLLAMA_MODELS", filepath.Join(home, ".ollama/models"))
	t.Setenv("BQTRAIN_PYTHON", "")
	root := t.TempDir()
	f := &snapshotFixture{files: map[string]map[string]string{
		qwenSnapshot:                  {".gitattributes": "test", "tokenizer.json": "{}", "config.json": "{}", "model.safetensors.index.json": `{"weight_map":{"layer1":"model-00001-of-00002.safetensors","layer2":"model-00002-of-00002.safetensors"}}`, "model-00001-of-00002.safetensors": "testA", "model-00002-of-00002.safetensors": "testB", "chat_template.jinja": "sample"},
		"Test/Base":                   {"model.safetensors": "base", "tokenizer.model": "test", "config.json": "{}", "pytorch_model.bin": "exclude"},
		"Test/MLX":                    {"4-bit/config.json": "{}", "4-bit/model.safetensors": "four", "4-bit/tokenizer.json": "{}", "4-bit/tokenizer/extra.json": "{}", "8bit/config.json": "{}", "8bit/model.safetensors": "eight"},
		"Test/Mini-GGUF":              {"q/Tiny-Q4_K_M-00001-of-00002.gguf": "GGUF" + strings.Repeat("1", 40), "q/Tiny-Q4_K_M-00002-of-00002.gguf": "GGUF" + strings.Repeat("4", 40), "Tiny-Q8_0.gguf": "GGUF" + strings.Repeat("2", 40), "mmproj-F16.gguf": "GGUF" + strings.Repeat("3", 40), "MTP/mtp-F16.gguf": "GGUF" + strings.Repeat("5", 40)},
		"Test/Adapter":                {"adapter_config.json": "{}", "adapter_model.safetensors": "adapter"},
		"Test/Images":                 {"model_index.json": "{}", "encoder/config.json": "{}", "encoder/model.safetensors": "vision"},
		"Test/Resume":                 {"config.json": "{}", "model.safetensors": strings.Repeat("r", 262144)},
		"Test/BadIndex":               {"config.json": "{}", "model.safetensors": "abc", "model.safetensors.index.json": `{"weight_map":{"w":"missing.safetensors"}}`},
		"Test/BadHash":                {"config.json": "{}", "model.safetensors": "bad"},
		"Test/BadPath":                {"../escape": "bad"},
		"Test/NoIndex":                {"model-00001-of-00002.safetensors": "ab", "model-00002-of-00002.safetensors": "cd"},
		"Test/Whisper":                {"config.json": `{"model_type":"whisper"}`, "tokenizer.json": "{}", "model.safetensors": "voice", "pytorch_model.bin": "never"},
		"unslothai/whisper-base-GGUF": {"whisper-base.bin": "ggml"},
		"audio-cpp/audio.cpp-gguf":    {"Qwen3-ASR-0.6B-GGUF/qwen3-asr-0.6b-q8_0.gguf": "GGUF" + strings.Repeat("0", 40), "other/file.gguf": "never"},
	}}
	ms := source == "modelscope"
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ms && r.Header.Get("Authorization") != "" || !ms && r.Header.Get("Authorization") != "Bearer hf_synthetic_only" {
			t.Error("wrong credential scope")
			w.WriteHeader(403)
			return
		}
		p := r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		if p == "/api/models" || p == "/openapi/v1/models" {
			rows := []data{{"id": qwenSnapshot, "tags": []string{"library:safetensors"}}}
			if ms {
				json.NewEncoder(w).Encode(data{"data": data{"models": rows, "total_count": 1}})
			} else {
				json.NewEncoder(w).Encode(rows)
			}
			return
		}
		for id, files := range f.files {
			if ms && p == "/"+id+".git/info/refs" {
				fmt.Fprint(w, "00000038"+scopeHash+" HEAD\x00side-band\n0000")
				return
			}
			if ms && p == "/openapi/v1/models/"+id {
				json.NewEncoder(w).Encode(data{"data": data{"id": id, "tags": []string{"library:safetensors"}}})
				return
			}
			if ms && p == "/api/v1/models/"+id+"/repo/files" || !ms && p == "/api/models/"+id {
				if ms && r.URL.Query().Get("Revision") != scopeHash {
					t.Error("unpinned listing")
				}
				names := []string{}
				for n := range files {
					names = append(names, n)
				}
				sort.Strings(names)
				entries := []data{}
				for _, n := range names {
					b := files[n]
					hash := fmt.Sprintf("%x", sha256.Sum256([]byte(b)))
					if id == "Test/BadHash" {
						hash = strings.Repeat("0", 64)
					}
					if ms {
						entries = append(entries, data{"Path": n, "Size": len(b), "Sha256": hash, "IsLFS": strings.HasSuffix(n, ".safetensors")})
					} else {
						entries = append(entries, data{"rfilename": n, "size": len(b), "lfs": data{"sha256": hash}})
					}
				}
				if ms {
					json.NewEncoder(w).Encode(data{"Code": 200, "Data": data{"Files": entries}})
				} else {
					json.NewEncoder(w).Encode(data{"sha": scopeHash, "id": id, "siblings": entries})
				}
				return
			}
			prefix := "/" + id + "/resolve/" + scopeHash + "/"
			if ms {
				prefix = "/models" + prefix
			}
			if n, ok := strings.CutPrefix(p, prefix); ok {
				b, ok := files[n]
				if !ok {
					t.Error("bad file path", p)
					w.WriteHeader(404)
					return
				}
				if b == "never" {
					t.Error("unsafe file selected", n)
				}
				if id == "Test/Resume" && n == "model.safetensors" || f.browser.Load() && id == qwenSnapshot && n == "model-00002-of-00002.safetensors" {
					if !f.paused.Swap(true) {
						w.Write([]byte(b[:65536]))
						w.(http.Flusher).Flush()
						<-r.Context().Done()
						return
					}
					if r.Header.Get("Range") == "bytes=65536-" {
						f.resumed.Store(true)
					}
				}
				http.ServeContent(w, r, n, time.Time{}, strings.NewReader(b))
				return
			}
		}
		t.Error("unexpected provider path", p)
		w.WriteHeader(404)
	}))
	t.Cleanup(h.Close)
	base := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = base })
	a := localApp(t, root, studio.Config{ShareHub: true})
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": h.URL})
	call(t, a, "/api/settings/hugging-face-token", "PUT", data{"token": "hf_synthetic_only"})
	call(t, a, "/api/settings/hub/source", "PUT", data{"source": source})
	up, _ := url.Parse(h.URL)
	http.DefaultTransport = scopeTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "127.0.0.1" {
			return base.RoundTrip(r)
		}
		if !ms || r.URL.Host != "www.modelscope.cn" || r.URL.Scheme != "https" {
			return nil, fmt.Errorf("unexpected outbound host")
		}
		r = r.Clone(r.Context())
		r.URL.Scheme, r.URL.Host = up.Scheme, up.Host
		return base.RoundTrip(r)
	})
	return a, f, root
}

func waitSnapshot(t *testing.T, a *App, repo, variant, want string) data {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		row := parse(t, call(t, a, "/api/hub/download-status?repo_id="+repo+"&gguf_variant="+variant, "GET", nil))
		if want == "paused" && row["downloaded_bytes"].(float64) >= 65536 || row["state"] == want {
			return row
		}
		if time.Now().After(deadline) || row["state"] != "running" && row["state"] != "cancelling" {
			t.Fatalf("%s %s wanted %s: %v", repo, variant, want, row)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLocalSnapshotMatrix(t *testing.T) {
	for _, source := range []string{"huggingface", "modelscope"} {
		t.Run(source, func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			a, f, root := setupSnapshot(t, source)
			if !strings.Contains(call(t, a, "/api/settings/download-transport", "GET", nil), `"xet_available":false`) {
				t.Fatal("fake xet")
			}
			for _, test := range []struct {
				id, q, format string
				skip          []string
			}{
				{qwenSnapshot, "", "safetensors", nil}, {"Test/Base", "", "safetensors", []string{"pytorch_model.bin"}},
				{"Test/MLX", "4-bit", "mlx", []string{"8bit/config.json", "8bit/model.safetensors"}},
				{"Test/Mini-GGUF", "Q4_K_M", "gguf", []string{"Tiny-Q8_0.gguf"}},
				{"Test/Adapter", "", "adapter", nil}, {"Test/Images", "", "diffusers", nil},
			} {
				id, q := test.id, test.q
				input := data{"repo_id": id, "transport_mode": "auto", "hub_source": source}
				if q != "" {
					if !strings.Contains(call(t, a, "/api/hub/gguf-variants?repo_id="+id, "GET", nil), q) {
						t.Fatal("variant missing", q)
					}
					input["gguf_variant"] = q
				}
				plan := parse(t, call(t, a, "/api/hub/transport-status?plan=true&repo_id="+id+"&gguf_variant="+q, "GET", nil))
				if plan["revision"] != scopeHash || plan["file_count"] != float64(len(f.files[id])-len(test.skip)) {
					t.Fatal(id, plan)
				}
				input["revision"] = plan["revision"]
				base := os.Getenv("HF_HUB_CACHE")
				if id == "Test/Base" {
					dir := t.TempDir()
					input["download_dir"] = dir
					base = filepath.Join(dir, "hub")
					input["transport_mode"] = "http"
				}
				call(t, a, "/api/hub/download", "POST", input)
				done := waitSnapshot(t, a, id, q, "complete")
				if done["expected_bytes"] != plan["expected_bytes"] || done["downloaded_bytes"] != plan["expected_bytes"] || done["transport"] != "http" {
					t.Fatal(id, done)
				}
				folder := filepath.Join(base, "models--"+strings.ReplaceAll(id, "/", "--"))
				if raw, _ := os.ReadFile(filepath.Join(folder, "refs/main")); string(raw) != scopeHash {
					t.Fatal("wrong revision")
				}
				for n, b := range f.files[id] {
					raw, err := os.ReadFile(filepath.Join(folder, "snapshots", scopeHash, n))
					if slices.Contains(test.skip, n) {
						if !os.IsNotExist(err) {
							t.Fatalf("unexpected file %s", n)
						}
						continue
					}
					if err != nil || !bytes.Equal(raw, []byte(b)) {
						t.Fatalf("wrong data %s %s", id, n)
					}
				}
				endpoint := "cached-models"
				if test.format == "gguf" {
					endpoint = "cached-gguf"
				}
				var inv struct{ Cached []data }
				_ = json.Unmarshal([]byte(call(t, a, "/api/hub/"+endpoint, "GET", nil)), &inv)
				found := false
				for _, row := range inv.Cached {
					if row["repo_id"] == id && row["model_format"] == test.format && row["format_variant"] == q && row["partial"] == false {
						found = true
					}
				}
				if !found {
					t.Fatal("missing cache", id, q, test.format)
				}
				t.Log("verified files, ref & inventory", id, q, plan["file_count"], test.format)
			}
			// A file-scoped job must not pull the adjacent speech weights.
			call(t, a, "/api/hub/download", "POST", data{"repo_id": "Test/Whisper", "files": []string{"config.json"}, "scope_id": "config", "hub_source": source, "revision": scopeHash})
			waitSnapshot(t, a, "Test/Whisper", "@config", "complete")
			entries, e := os.ReadDir(filepath.Join(os.Getenv("HF_HUB_CACHE"), "models--Test--Whisper", "snapshots", scopeHash))
			if e != nil || len(entries) != 1 || entries[0].Name() != "config.json" {
				t.Fatal("wrong scope", entries, e)
			}
			for _, id := range []string{"Test/BadPath", "Test/BadHash", "Test/BadIndex", "Test/NoIndex"} {
				call(t, a, "/api/hub/download", "POST", data{"repo_id": id})
				waitSnapshot(t, a, id, "", "error")
				if _, err := os.Stat(filepath.Join(os.Getenv("HF_HUB_CACHE"), "models--"+strings.ReplaceAll(id, "/", "--"), "refs/main")); !os.IsNotExist(err) {
					t.Fatal("published invalid snapshot")
				}
			}
			for _, input := range []data{{"repo_id": qwenSnapshot, "transport_mode": "xet"}, {"repo_id": qwenSnapshot, "hub_source": "wrong"}} {
				if code, _ := requestLocal(a.State().Base, "/api/hub/download", "POST", input, false); code != 400 {
					t.Fatal(code)
				}
			}
			if code, raw := requestLocal(a.State().Base, "/api/hub/transport-status?plan=true&repo_id=Test/Base&revision=deadbeef", "GET", nil, false); code != 400 || !strings.Contains(raw, "版本已变更") {
				t.Fatal(code, raw)
			}
			const repo = "Test/Resume"
			args := data{"repo_id": repo}
			started := parse(t, call(t, a, "/api/hub/download", "POST", args))
			waitSnapshot(t, a, repo, "", "paused")
			call(t, a, "/api/hub/download/cancel", "POST", data{"repo_id": repo, "generation": started["generation"]})
			waitSnapshot(t, a, repo, "", "cancelled")
			if a.State().PID != 0 {
				t.Fatal("Studio launched")
			}
			if err := a.Stop(); err != nil {
				t.Fatal(err)
			}
			a = localApp(t, root, studio.Config{ShareHub: true})
			if !strings.Contains(call(t, a, "/api/hub/active-downloads?history=true", "GET", nil), repo) {
				t.Fatal("missing history")
			}
			call(t, a, "/api/hub/download", "POST", args)
			waitSnapshot(t, a, repo, "", "complete")
			if !f.resumed.Load() || a.State().PID != 0 {
				t.Fatal("did not resume natively")
			}
			call(t, a, "/api/hub/download-history", "DELETE", nil)
			if strings.Contains(call(t, a, "/api/hub/active-downloads?history=true", "GET", nil), repo) || !strings.Contains(call(t, a, "/api/hub/cached-models", "GET", nil), repo) {
				t.Fatal("clearing history should only remove records")
			}
		})
	}
}

func TestSnapshotBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires Chromium")
	}
	for _, source := range []string{"modelscope", "huggingface"} {
		t.Run(source, func(t *testing.T) {
			a, fixture, _ := setupSnapshot(t, source)
			fixture.files[qwenSnapshot]["model-00002-of-00002.safetensors"] = strings.Repeat("s", 131072)
			fixture.browser.Store(true)
			browserFixture(t, a, "snapshot")
			if !fixture.resumed.Load() {
				t.Fatal("browser retry did not use Range")
			}
			if a.State().PID != 0 || len(a.Logs()) != 0 {
				t.Fatal(a.Logs())
			}
		})
	}
}

// Explicit opt-in. Fetch only public config and optionally vocab, never a weight file.
func TestPublicSnapshotConfig(t *testing.T) {
	if os.Getenv("BQ_PUBLIC_SNAPSHOT") != "1" {
		t.Skip("public catalog and config.json only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	for _, source := range []string{"modelscope", "huggingface"} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			a := localApp(t, root, studio.Config{})
			call(t, a, "/api/settings/hub/source", "PUT", data{"source": source})
			plan := parse(t, call(t, a, "/api/hub/transport-status?plan=true&repo_id="+qwenSnapshot, "GET", nil))
			t.Log("metadata only for snapshot:", plan["file_count"], plan["expected_bytes"])
			call(t, a, "/api/hub/download", "POST", data{"repo_id": qwenSnapshot, "scope_id": "config", "files": []string{"config.json"}, "hub_source": source, "revision": plan["revision"]})
			status := waitSnapshot(t, a, qwenSnapshot, "@config", "complete")
			folder := filepath.Join(root, "huggingface/hub/models--Qwen--Qwen3.5-0.8B/snapshots", plan["revision"].(string))
			entries, err := os.ReadDir(folder)
			if err != nil || len(entries) != 1 || entries[0].Name() != "config.json" {
				t.Fatal(err, entries)
			}
			b, err := os.ReadFile(filepath.Join(folder, "config.json"))
			if err != nil || !json.Valid(b) || !bytes.Contains(b, []byte("Qwen")) || status["downloaded_bytes"] != float64(len(b)) || a.State().PID != 0 {
				t.Fatal(err, status)
			}
			t.Log("verified config.json", len(b))
			if os.Getenv("BQ_PUBLIC_VOCAB") == "1" {
				call(t, a, "/api/hub/download", "POST", data{"repo_id": qwenSnapshot, "scope_id": "vocab", "files": []string{"vocab.json"}, "hub_source": source, "revision": plan["revision"]})
				waitSnapshot(t, a, qwenSnapshot, "@vocab", "complete")
				raw, err := os.ReadFile(filepath.Join(folder, "vocab.json"))
				if err != nil || !json.Valid(raw) || len(raw) < 100 {
					t.Fatal(err, len(raw))
				}
				t.Logf("verified vocab.json %d bytes %x", len(raw), sha256.Sum256(raw))
			}
		})
	}
}

func TestSnapshotRouting(t *testing.T) {
	// Simulate an already authenticated Studio, without invoking its launcher.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/login" {
			fmt.Fprint(w, `{"access_token":"only_remote"}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer only_remote" {
			t.Error("missing remote auth")
		}
		if r.Method == "POST" {
			var input data
			if json.NewDecoder(r.Body).Decode(&input) != nil || input["transport_mode"] != "xet" {
				t.Error("altered remote download")
			}
		}
		fmt.Fprint(w, `{"remote":true}`)
	}))
	defer server.Close()
	input := data{"repo_id": qwenSnapshot, "transport_mode": "xet"}
	remote := remoteApp(t, t.TempDir(), server.URL, "user", "mock")
	checkProxy := func(a *App) {
		t.Helper()
		for _, path := range []string{"/api/hub/transport-status?repo_id=" + qwenSnapshot, "/api/hub/active-downloads", "/api/hub/download-status?repo_id=" + qwenSnapshot} {
			if !strings.Contains(call(t, a, path, "GET", nil), "remote") {
				t.Fatal(path)
			}
		}
		if !strings.Contains(call(t, a, "/api/hub/download", "POST", input), "remote") {
			t.Fatal("did not forward download")
		}
	}
	checkProxy(remote)
	client, err := studio.NewClient(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Login(t.Context(), "test", "mock"); err != nil {
		t.Fatal(err)
	}
	a, _, _ := setupSnapshot(t, "huggingface")
	a.mu.Lock()
	a.client = client
	a.local.cfg.StudioInference = true
	a.state.ManagedLogin = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.client = nil
		a.mu.Unlock()
		client.Close()
	}()
	plan := parse(t, call(t, a, "/api/hub/transport-status?plan=true&repo_id="+qwenSnapshot, "GET", nil))
	if plan["file_count"] != float64(7) {
		t.Fatal(plan)
	}
	call(t, a, "/api/hub/download", "POST", data{"repo_id": qwenSnapshot})
	waitSnapshot(t, a, qwenSnapshot, "", "complete")
	if !strings.Contains(call(t, a, "/api/hub/cached-models", "GET", nil), qwenSnapshot) {
		t.Fatal("missing managed owner snapshot")
	}
	a.mu.Lock()
	a.state.ManagedLogin = false
	a.mu.Unlock()
	checkProxy(a)
}

func TestSpeechSnapshot(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	a, _, _ := setupSnapshot(t, "huggingface")
	const path = "/api/inference/audio/stt/download"
	for _, item := range []struct {
		engine, model string
		wantError     bool
	}{
		{"transformers", "Test/Whisper", false},
		{"transformers", "Test/Base", true},
		{"gguf", "base", false},
		{"audiocpp", "audio-cpp/audio.cpp-gguf/Qwen3-ASR-0.6B-GGUF", false},
	} {
		job := parse(t, call(t, a, path, "POST", data{"engine": item.engine, "model": item.model}))
		id := job["download_id"].(string)
		deadline := time.Now().Add(5 * time.Second)
		for job["downloading"] == true && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond * 10)
			job = parse(t, call(t, a, path+"-status?download_id="+id, "GET", nil))
		}
		if job["native_models"] != true || job["downloading"] != false || (job["error"] != "") != item.wantError || !item.wantError && job["bytes_done"] != job["bytes_total"] {
			t.Fatal(item, job)
		}
	}
	if a.State().PID != 0 {
		t.Fatal("started Studio")
	}
}
