//go:build !windows

package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/hostenv"
)

func TestLocalAlwaysOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	root := t.TempDir()
	a := newApp(root)
	if err := a.Configure(hostenv.Config{}); err != nil {
		t.Fatal(err)
	}
	a.startup(t.Context())
	defer a.Stop()
	for i := 0; i < 300 && a.State().Phase != "running"; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if a.State().Phase != "running" || a.State().Python != "" {
		t.Fatal("expected a cold Go gateway")
	}
	for _, endpoint := range []string{"scheduled-tasks", "scheduled-tasks/runs", "inference/models", "system/hardware"} {
		call(t, a, "/api/"+endpoint, "GET", nil)
	}
	for _, endpoint := range []string{"train/status", "export/status", "train/hardware", "system/hardware"} {
		requestLocal(a.State().Base, "/api/"+endpoint, "GET", nil, true)
	}
	if len(a.Logs()) != 0 || a.State().PID != 0 {
		t.Fatal("a passive request started a training process")
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
}

func taskPost(t *testing.T, a *App, path string, body data, want int) data {
	t.Helper()
	code, raw := requestLocal(a.State().Base, "/api/scheduled-tasks"+path, "POST", body, false)
	if code != want {
		t.Fatalf("%d %.200s", code, raw)
	}
	return parse(t, raw)
}
func awaitTask(t *testing.T, a *App, id string) data {
	t.Helper()
	for range 400 {
		res := parse(t, call(t, a, "/api/scheduled-tasks/"+id, "GET", nil))
		if run, ok := res["lastRun"].(data); ok {
			if run["status"] == "failed" {
				t.Fatal(run)
			}
			if run["status"] == "succeeded" {
				return run
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("task did not finish: %s %v", call(t, a, "/api/scheduled-tasks", "GET", nil), a.Logs())
	return nil
}

func TestScheduledNativeEngine(t *testing.T) {
	file, dir := os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	if file == "" || dir == "" {
		t.Skip("requires a synthetic tiny model")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	t.Setenv("PATH", t.TempDir())
	a := localApp(t, t.TempDir(), hostenv.Config{LlamaDir: dir})
	call(t, a, "/api/chat/threads", "POST", data{"id": "test", "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8, "temperature": 0}})
	v := taskPost(t, a, "", data{"title": "local", "prompt": "apple", "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}, "threadId": "test", "model": file, "allowModelLoad": true, "notify": "none"}, 201)
	id := v["id"].(string)
	taskPost(t, a, "/"+id+"/run", data{"loadModel": true}, 202)
	r := awaitTask(t, a, id)
	if r["threadId"] != "test" || !strings.Contains(call(t, a, "/api/chat/threads/test/messages", "GET", nil), "scheduledTask") || a.State().PID != 0 || a.State().ModelCount != 1 {
		t.Fatal(r)
	}
	call(t, a, "/api/inference/unload", "POST", data{"model_path": file})
	if a.State().ModelCount != 0 {
		t.Fatal("still resident")
	}
}
