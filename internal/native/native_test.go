package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func testService(t *testing.T) *Service {
	s, e := New(t.Context(), t.TempDir(), studio.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(s.Close)
	return s
}

func TestArguments(t *testing.T) {
	s := testService(t)
	args, e := s.arguments(&server{file: "/tmp/model.gguf", alias: "model", ctx: 2048, proj: "mmproj.gguf", ple: "table.gguf_file"}, M{
		"n_parallel":             2,
		"max_seq_length":         2048,
		"cache_type_kv":          "q8_0",
		"n_batch":                512,
		"n_ubatch":               64,
		"gpu_memory_mode":        "manual",
		"gpu_layers":             8,
		"n_cpu_moe":              3,
		"speculative_type":       "mtp+ngram",
		"load_mode":              "mmap",
		"spec_draft_n_max":       4,
		"ctx_checkpoints":        3,
		"cache_ram":              0,
		"reasoning_budget":       12,
		"chat_template_override": "{{ messages }}",
		"llama_extra_args":       []any{"--top-k", "17"},
	})
	if e != nil {
		t.Fatal(e)
	}
	for _, v := range []string{
		"--ctx-size 4096",
		"--parallel 2",
		"--cache-type-k q8_0",
		"--cache-type-v q8_0",
		"--gpu-layers 8",
		"--n-cpu-moe 3",
		"--spec-type draft-mtp,ngram-mod",
		"--ctx-checkpoints 3",
		"--cache-ram 0",
		"--reasoning-budget 12",
		"--spec-draft-n-max 4",
		"--load-mode mmap",
		"--batch-size 512",
		"--ubatch-size 64",
		"--top-k 17",
		"--chat-template {{ messages }}",
		"--mmproj mmproj.gguf",
		"--ple table.gguf_file",
	} {
		if !strings.Contains(strings.Join(args, " "), v) {
			t.Fatal("missing", v, args)
		}
	}
	for _, v := range []string{"--host", "--port", "--api-key", "--model", "--path", "--rpc", "--webui", "--log-file", "--tools"} {
		if _, e = s.arguments(&server{}, M{"llama_extra_args": []any{v, "x"}}); e == nil {
			t.Fatal("allowed", v)
		}
	}
}

func TestCancelStream(t *testing.T) {
	s := testService(t)
	ready := make(chan struct{})
	released := make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer key" {
			t.Error("bad route")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {}\n\n"))
		w.(http.Flusher).Flush()
		close(ready)
		<-r.Context().Done()
		close(released)
	}))
	defer fake.Close()
	s.models = []*server{{base: fake.URL, id: "model", key: "key", alias: "alias"}}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		req := httptest.NewRequest("POST", "/api/inference/chat/completions", strings.NewReader(`{"model":"model","stream":true,"cancel_id":"only"}`))
		req.Header.Set("Content-Type", "application/json")
		s.Handle(httptest.NewRecorder(), req, nil, 0)
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	_, e := s.chat(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "inference/cancel", M{"cancel_id": "only"}, nil)
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("upstream not cancelled")
	}
	<-finished
}

func TestNativeAbnormalExit(t *testing.T) {
	if os.Getenv("BQ_NATIVE_FIXTURE") == "" {
		t.Skip("requires GGUF fixture")
	}
	s := testService(t)
	s.cfg.LlamaDir = os.Getenv("BQ_NATIVE_ENGINE")
	file := os.Getenv("BQ_NATIVE_FIXTURE")
	_, e := s.load(httptest.NewRequest("POST", "/", nil), file, "", M{"max_seq_length": 512})
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	child := s.models[0]
	s.mu.Unlock()
	proc, e := os.FindProcess(child.pid)
	if e != nil {
		t.Fatal(e)
	}
	if e = proc.Kill(); e != nil {
		t.Fatal(e)
	}
	select {
	case <-child.done:
	case <-time.After(5 * time.Second):
		t.Fatal("process not reaped")
	}
	s.mu.Lock()
	n := len(s.models)
	s.mu.Unlock()
	if n != 0 {
		t.Fatal("stale resident")
	}
}

func TestInvalidMetadata(t *testing.T) {
	for _, files := range [][]file{
		{{Name: "../outside.gguf", Size: 64}},
		{{Name: "q-00001-of-00002.gguf", Size: 64}},
		{{Name: "/tmp/bad.gguf", Size: 64}},
		{{Name: "q.gguf", Size: -1}},
	} {
		if validatePlan(files) == nil {
			t.Fatal(files)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f, err := os.CreateTemp(t.TempDir(), "model")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if verify(ctx, f, file{Size: 3}) != context.Canceled {
		t.Fatal("check ignored cancellation")
	}
}

func TestLegacyCache(t *testing.T) {
	for _, supportsRange := range []bool{true, false} {
		s := testService(t)
		root, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		const folder = "models--test--tiny"
		if err = cacheDir(root, join(folder, "blobs")); err != nil {
			t.Fatal(err)
		}
		if err = cacheDir(root, join(folder, ".bq-part")); err != nil {
			t.Fatal(err)
		}
		payload := []byte("GGUF" + strings.Repeat("fixture", 1024))
		meta := file{Name: "test.gguf", Size: int64(len(payload))}
		meta.LFS.SHA256 = fmt.Sprintf("%x", sha256.Sum256(payload))
		part := join(folder, "blobs", meta.LFS.SHA256+".incomplete")
		if err = root.WriteFile(part, payload[:128], 0600); err != nil {
			t.Fatal(err)
		}
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Range") != "bytes=128-" {
				t.Error("legacy offset missing")
			}
			if !supportsRange {
				r.Header.Del("Range")
			}
			http.ServeContent(w, r, "test", time.Time{}, bytes.NewReader(payload))
		}))
		defer origin.Close()
		if err = s.fetchFile(t.Context(), &download{repo: "test/tiny"}, root, origin.URL, "", "aabbccdd", folder, meta); err != nil {
			t.Fatal(err)
		}
		if old, err := root.ReadFile(part); err != nil || !bytes.Equal(old, payload[:128]) {
			t.Fatal("legacy cache changed")
		}
		if got, err := root.ReadFile(join(folder, "snapshots/aabbccdd/test.gguf")); err != nil || !bytes.Equal(got, payload) {
			t.Fatal("incomplete model")
		}
		if err = root.Symlink("blobs", join(folder, "refs")); err != nil {
			t.Fatal(err)
		}
		if cacheDir(root, join(folder, "refs")) == nil {
			t.Fatal("accepted cache redirect")
		}
	}
}

func TestOllamaReadOnly(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := join(home, ".ollama/models")
	t.Setenv("OLLAMA_MODELS", dir)
	base := join(dir, "manifests/registry.ollama.ai/library/demo")
	os.MkdirAll(base, 0700)
	os.MkdirAll(join(dir, "blobs"), 0700)
	digest := strings.Repeat("a", 64)
	path := join(dir, "blobs", "sha256-"+digest)
	if err := os.WriteFile(path, []byte("GGUF"+digest), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(base, "latest"), []byte(`{"layers":[{"mediaType":"application/vnd.ollama.image.model","digest":"sha256:`+digest+`"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	s := testService(t)
	w, found := s.find(path, "")
	if !found || w.source != "ollama" || w.label != "library/demo/latest" {
		t.Fatal(w)
	}
	if _, err := s.manageFiles("hub/local/delete", "DELETE", M{"id": path, "path": path}); err == nil {
		t.Fatal("deleted shared weight")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

func TestCrashRecovery(t *testing.T) {
	root := t.TempDir()
	open := func() *Service {
		s, e := New(t.Context(), root, studio.Config{}, func(string) {})
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	if err := putThread(s.db, M{"id": "t", "title": "test", "modelType": "base", "createdAt": 1}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"local", "studio"} {
		if err := putMessage(s.db, M{
			"threadId":  "t",
			"id":        id,
			"role":      "assistant",
			"content":   []M{{"type": "text", "text": "partial"}, {"type": "tool-call", "pending": true, "args": M{"pending": true}}},
			"metadata":  M{"bqNativePending": id == "local", "generationSettled": false},
			"createdAt": 2,
		}); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	s = open()
	defer s.Close()
	for _, id := range []string{"local", "studio"} {
		msg, err := one(s.db, messages+" AND id=?", "t", id)
		if err != nil {
			t.Fatal(err)
		}
		card := obj(list(msg["content"])[1])
		if card["pending"] != (id == "studio") || obj(card["args"])["pending"] != true {
			t.Fatal(msg)
		}
		if obj(msg["metadata"])["generationSettled"] != (id == "local") || !strings.Contains(encode(msg), "partial") {
			t.Fatal(msg)
		}
	}
}

func TestFolderScope(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := testService(t)
	dir := t.TempDir()
	model := join(dir, "one.gguf")
	if err := os.WriteFile(model, []byte("GGUF"+strings.Repeat("a", 40)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(join(dir, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	child := join(dir, "child", "two.gguf")
	if err := os.Symlink(model, child); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		path       string
		deep, want bool
	}{{dir, true, true}, {model, false, true}, {dir, false, false}} {
		_, err := s.hub(httptest.NewRecorder(), httptest.NewRequest("POST", "/", nil), "hub/scan-folders", M{"path": step.path, "recursive": step.deep}, nil)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, w := range s.inventory() {
			if w.path == child {
				found = true
			}
		}
		if found != step.want {
			t.Fatal(step)
		}
	}
	if _, err := s.manageFiles("hub/local/delete", "DELETE", M{"id": model, "path": child}); err == nil {
		t.Fatal("forged identity accepted")
	}
	if _, err := os.Stat(model); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotSafeguards(t *testing.T) {
	s := testService(t)
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const folder = "models--test--model"
	const rev = "1234abcd"
	if err = cacheDir(root, join(folder, ".bq-part")); err != nil {
		t.Fatal(err)
	}
	meta := file{Name: "config.json", Size: 6}
	meta.LFS.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("abcdef")))
	cdn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Referer") != "" {
			t.Error("redirect leaked credentials")
		}
		w.Header().Set("Content-Range", "bytes 0-2/6")
		w.WriteHeader(206)
		fmt.Fprint(w, "def")
	}))
	defer cdn.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=3-" || r.Header.Get("Authorization") != "Bearer synthetic" {
			t.Error("wrong request")
		}
		http.Redirect(w, r, cdn.URL, 302)
	}))
	defer origin.Close()
	part := join(folder, ".bq-part", partialName(origin.URL, rev, meta))
	if err = root.WriteFile(part, []byte("abc"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch := func() error {
		return s.fetchFile(t.Context(), &download{repo: "test/model"}, root, origin.URL, "synthetic", rev, folder, meta)
	}
	if err = fetch(); err == nil || !strings.Contains(err.Error(), "续传范围") {
		t.Fatalf("accepted bad range %v", err)
	}
	if b, err := root.ReadFile(part); err != nil || string(b) != "abc" {
		t.Fatal("damaged partial")
	}
	final := join(folder, "snapshots", rev, meta.Name)
	if err = root.WriteFile(final, []byte("prior!"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = fetch(); err == nil {
		t.Fatal("accepted a conflicting cache file")
	}
	if data, err := root.ReadFile(final); err != nil || string(data) != "prior!" {
		t.Fatal("overwrote user data")
	}
}
