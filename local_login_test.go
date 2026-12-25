//go:build !windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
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

// A launcher fixture reports a dedicated, isolated HTTP service, then waits
// for the normal child teardown signal. No user's Studio is contacted.
func TestStudioLoginIsolation(t *testing.T) {
	var attempts atomic.Int32
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			switch attempts.Add(1) {
			case 1:
				w.WriteHeader(http.StatusGatewayTimeout)
			case 2, 3:
				w.WriteHeader(http.StatusUnauthorized)
			default:
				fmt.Fprint(w, `{"access_token":"change","must_change_password":true}`)
			}
		case "/api/auth/change-password":
			if r.Header.Get("Authorization") != "Bearer change" {
				t.Error("missing reset token")
			}
			fmt.Fprint(w, `{"access_token":"ready","refresh_token":"r"}`)
		case "/api/train/status":
			if r.Header.Get("Authorization") != "Bearer ready" {
				t.Error("used unauthenticated client")
			}
			fmt.Fprint(w, `{"phase":"idle"}`)
		default:
			t.Errorf("unexpected Studio call %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer auth.Close()
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	file, dir := os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	fixture := filepath.Join(root, "fixture")
	port := strings.TrimPrefix(auth.URL, "http://127.0.0.1:")
	if err := os.WriteFile(fixture, []byte("#!/bin/sh\necho BQTRAIN_PORT="+port+"\nexec /bin/sleep 75\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a := localApp(t, root, studio.Config{Python: fixture, LlamaDir: dir})
	base := a.State().Base
	verify := func(login, reset bool) {
		t.Helper()
		st := a.State()
		if st.Base != base || st.Phase != "running" || st.StudioLogin != login || st.PasswordRequired != reset {
			t.Fatalf("bad login state %v %v %s", st.StudioLogin, st.PasswordRequired, st.Phase)
		}
		for _, path := range []string{"system/live", "inference/models", "inference/status", "chat/threads", "hub/active-downloads"} {
			call(t, a, "/api/"+path, "GET", nil)
		}
	}
	train := func(want int) {
		t.Helper()
		code, body := requestLocal(base, "/api/train/status", "GET", nil, true)
		if code != want {
			t.Fatalf("%d %s %v", code, body, a.Logs())
		}
	}
	if a.StartStudio() == nil {
		t.Fatal("expected temporary failure")
	}
	train(503)
	verify(false, false)
	if a.State().PID != 0 {
		t.Fatal("temporary failure retained a process")
	}
	if a.StartStudio() == nil {
		t.Fatal("expected login")
	}
	train(401)
	verify(true, false)
	if e := a.Login("unsloth", "bad"); !errors.Is(e, studio.ErrCredentials) {
		t.Fatal(e)
	}
	verify(true, false)
	if file != "" && dir != "" {
		call(t, a, "/api/inference/load", "POST", data{"model_path": file, "max_seq_length": 512, "llama_extra_args": []string{"--seed", "-1"}})
	}
	started := make(chan struct{})
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/models/") {
			json.NewEncoder(w).Encode(data{"sha": "abcdef00", "siblings": []data{{"rfilename": "fixture-Q4_K_M.gguf", "size": 512, "lfs": data{"sha256": strings.Repeat("0", 64)}}}})
			return
		}
		close(started)
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}))
	defer hub.Close()
	call(t, a, "/api/settings/hub", "PUT", data{"hf_endpoint": hub.URL})
	job := data{"repo_id": "test/fixture-GGUF", "gguf_variant": "Q4_K_M"}
	result := parse(t, call(t, a, "/api/hub/download", "POST", job))
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("no download")
	}
	if !a.local.native.Busy() {
		t.Fatal("exit guard missed download")
	}
	if e := a.Login("unsloth", "initial"); !errors.Is(e, studio.ErrChangeRequired) {
		t.Fatal(e)
	}
	verify(true, true)
	train(401)
	job["generation"] = result["generation"]
	call(t, a, "/api/hub/download/cancel", "POST", job)
	if file != "" && dir != "" {
		if os.Getenv("BQ_NATIVE_PLAYWRIGHT") != "" {
			call(t, a, "/api/chat/settings", "PUT", data{"inferenceParams": data{"maxTokens": 8}})
			browserFixture(t, a, "login")
		}
		req := data{"model": file, "messages": []data{{"role": "user", "content": "test"}}, "max_tokens": 8, "stream": true}
		if !strings.Contains(call(t, a, "/api/inference/chat/completions", "POST", req), "[DONE]") {
			t.Fatal("missing stream")
		}
		call(t, a, "/api/chat/threads", "POST", data{"id": "t", "title": "test", "modelType": "base", "createdAt": 1})
		call(t, a, "/api/chat/threads/t/messages/u", "PUT", data{"id": "u", "role": "user", "threadId": "t", "content": []data{}, "createdAt": 1})
		req["max_tokens"] = 512
		call(t, a, "/api/inference/chat-runs", "POST", data{"runId": "r", "threadId": "t", "assistantMessageId": "aa", "userMessageId": "u", "requestPayload": req})
		call(t, a, "/api/inference/chat-runs/r/cancel", "POST", data{})
		if res := call(t, a, "/api/inference/chat-runs/r/events", "POST", data{}); !strings.Contains(res, `"status":"cancelled"`) {
			t.Fatal(res)
		}
	}
	if e := a.ChangePassword("initial", "changed-fixture"); e != nil {
		t.Fatal(e)
	}
	train(200)
	if st := a.State(); st.Base != base || st.Phase != "running" || st.StudioLogin || st.PasswordRequired || attempts.Load() != 4 {
		t.Fatal("did not recover")
	}
}

func TestModelStudioRequirement(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	root := t.TempDir()
	a := localApp(t, root, studio.Config{})
	for _, tc := range []struct {
		path string
		want bool
	}{
		{"org/Model", true},
		{"org/Model-MLX", true},
		{filepath.Join(root, "adapter.safetensors"), true},
		{filepath.Join(root, "missing.gguf"), false},
		{filepath.Join(root, "missing"), false},
		{"", false},
	} {
		status, body := requestLocal(a.State().Base, "/api/inference/load", "POST", data{"model_path": tc.path}, false)
		if got := status == 503 && strings.Contains(body, `"code":"model_requires_studio"`); got != tc.want {
			t.Fatalf("%s: %d %s", tc.path, status, body)
		}
	}
	if a.State().PID != 0 || len(a.Logs()) != 0 {
		t.Fatal("load request started Studio")
	}
}

func TestModelStudioBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires built frontend and Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", "")
	root := t.TempDir()
	dir := filepath.Join(root, "models", "Demo-Checkpoint")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for file, body := range map[string]string{
		filepath.Join(dir, "config.json"):          "{}",
		filepath.Join(dir, "model.safetensors"):    "fixture",
		filepath.Join(root, "models", "Demo.gguf"): "GGUF" + strings.Repeat("a", 48),
	} {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := localApp(t, root, studio.Config{})
	browserFixture(t, a, "model-studio")
	if a.State().PID != 0 {
		t.Fatal("unexpected Studio process")
	}
}
