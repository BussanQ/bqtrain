//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func TestLocalAlwaysOn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_PYTHON", "")
	root := t.TempDir()
	a := newApp(root)
	if err := a.Configure(studio.Config{AutoStart: false, StudioInference: true}); err != nil {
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
		t.Fatal("a passive request started Studio")
	}
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := a.Configure(studio.Config{Remote: "https://example.invalid", AutoStart: false}); err != nil {
		t.Fatal(err)
	}
	a.startup(t.Context())
	if a.State().Phase != "stopped" {
		t.Fatal("unexpected auto connection")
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
	a := localApp(t, t.TempDir(), studio.Config{LlamaDir: dir})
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

// Keep Studio's actual worker, owner routing, persistence and settlement.
// Substitute only the answer. This test must never call a provider or tool.
func scheduledStudioFixture(t *testing.T, dir string) (*App, string) {
	t.Helper()
	if os.Getenv("BQ_NATIVE_STUDIO") != "1" {
		t.Skip("requires isolated Studio")
	}
	root := t.TempDir()
	python := studio.Interpreter(root, studio.Config{})
	t.Setenv("HOME", t.TempDir())
	fixture := filepath.Join(root, "fixture")
	script := `import sys
from pathlib import Path
p=Path(sys.argv[-1])
source=p.read_text()
marker='    print("BQTRAIN_PORT='
assert source.count(marker)==1
hook="""
    import asyncio
    from core.scheduled_tasks import scheduler as jobs
    fixture_dir = Path(__file__).parent
    original_poll = jobs.db.poll
    def controlled_poll(now, *args):
        if (fixture_dir / "hold-reservation").exists():
            return None, now + 100
        return original_poll(now, *args)
    jobs.db.poll = controlled_poll
    async def simulated(app,task,run,cancel_event,holder):
        assert task['tools']==['web_search']
        if task['prompt']=='crash':
            (fixture_dir / "claimed").touch()
            while not (fixture_dir / "exit").exists():
                await asyncio.sleep(0.02)
            os._exit(17)
        return jobs.Answer('safe-simulated-answer','','fixture')
    jobs.generate_answer=simulated
"""
exec(compile(source.replace(marker,hook+marker),str(p),'exec'))
`
	if e := os.WriteFile(fixture, []byte("#!"+python+" -I\n"+script), 0700); e != nil {
		t.Fatal(e)
	}
	return localApp(t, root, studio.Config{Python: fixture, Tools: true, LlamaDir: dir}), root
}

func TestScheduledStudioHandoff(t *testing.T) {
	a, root := scheduledStudioFixture(t, "")
	task := taskPost(t, a, "", data{"title": "isolated", "prompt": "synthetic", "notify": "none", "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}, "tools": []string{"web_search"}}, 201)
	id := task["id"].(string)
	if task["requiresStudio"] != true {
		t.Fatal(task)
	}
	taskPost(t, a, "/"+id+"/run", nil, 202)
	if a.State().PID != 0 || !strings.Contains(call(t, a, "/api/scheduled-tasks", "GET", nil), "queued") {
		t.Fatal("task started Python")
	}
	if e := a.StartStudio(); e != nil {
		t.Fatal(e, a.Logs())
	}
	run := awaitTask(t, a, id)
	if !strings.Contains(call(t, a, "/api/chat/threads/"+run["threadId"].(string)+"/messages", "GET", nil), "safe-simulated-answer") {
		t.Fatal(run)
	}
	if strings.Count(call(t, a, "/api/scheduled-tasks/runs?since=0", "GET", nil), "taskTitle") != 1 {
		t.Fatal("duplicate run")
	}
	// Round-trip an entry created by the real Studio routes, using a
	// different desktop session in remote mode. Never enable this task.
	key, e := os.ReadFile(filepath.Join(root, "local.key"))
	if e != nil {
		t.Fatal(e)
	}
	remote := remoteApp(t, t.TempDir(), a.State().Origin, "unsloth", string(key))
	legacy := taskPost(t, remote, "", data{"title": "legacy", "prompt": "synthetic", "enabled": false, "notify": "none", "timezone": "UTC", "schedule": data{"kind": "daily", "time": "10:00"}}, 201)
	path := "/api/scheduled-tasks/" + legacy["id"].(string)
	if raw := call(t, a, path, "PATCH", data{"title": "edited-in-go"}); !strings.Contains(raw, "paused") {
		t.Fatal(raw)
	}
	if raw := call(t, remote, path, "GET", nil); !strings.Contains(raw, "edited-in-go") {
		t.Fatal(raw)
	}
	if raw := call(t, remote, "/api/scheduled-tasks/"+id, "GET", nil); !strings.Contains(raw, "succeeded") {
		t.Fatal(raw)
	}
}

func TestScheduledStudioExit(t *testing.T) {
	file, dir := os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	if file == "" || dir == "" {
		t.Skip("requires a synthetic GGUF")
	}
	a, root := scheduledStudioFixture(t, dir)
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite3", filepath.Join(root, "studio", "studio.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	call(t, a, "/api/inference/load", "POST", data{"model_path": file, "max_seq_length": 512})
	create := func(prompt string, tools bool) string {
		task := data{"title": prompt, "prompt": prompt, "notify": "none", "timezone": "UTC", "schedule": data{"kind": "hourly", "hours": 1}}
		if tools {
			task["tools"] = []string{"web_search"}
		} else {
			thread := "native-" + prompt
			call(t, a, "/api/chat/threads", "POST", data{"id": thread, "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8, "temperature": 0}})
			task["threadId"], task["model"], task["prompt"] = thread, file, "apple"
		}
		return taskPost(t, a, "", task, 201)["id"].(string)
	}
	// Stop before the handoff, then immediately start a new process and
	// crash it after the real Python worker has taken over its own run.
	for _, mode := range []string{"stop", "crash"} {
		nativeID := create(mode, false)
		if mode == "stop" {
			touch("hold-reservation")
		} else if err := os.Remove(filepath.Join(root, "hold-reservation")); err != nil {
			t.Fatal(err)
		}
		if err := a.StartStudio(); err != nil {
			t.Fatal(err)
		}
		a.mu.Lock()
		l, proc, done := a.local, a.proc, a.local.exited
		a.mu.Unlock()
		id := create(mode, true)
		run := taskPost(t, a, "/"+id+"/run", nil, 202)
		deadline := time.Now().Add(10 * time.Second)
		for {
			var worker string
			err := db.QueryRow("SELECT worker_id FROM scheduled_task_runs WHERE id=? AND status='running'", run["id"]).Scan(&worker)
			_, marker := os.Stat(filepath.Join(root, "claimed"))
			if err == nil && ((mode == "stop" && worker == proc.TaskWorker) || (mode == "crash" && worker != proc.TaskWorker && marker == nil)) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: handoff not reached: %v", mode, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
		if mode == "stop" {
			taskPost(t, a, "/"+nativeID+"/run", nil, 202)
			if err := a.stopManaged(l, proc, done); err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := db.Exec("UPDATE scheduled_tasks SET next_run_at=? WHERE id=?", time.Now().UnixMilli()-1000, nativeID); err != nil {
				t.Fatal(err)
			}
			touch("exit")
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("crashed Studio was not reaped")
			}
		}
		result := parse(t, call(t, a, "/api/scheduled-tasks/"+id, "GET", nil))["lastRun"].(data)
		if result["id"] != run["id"] || result["status"] != "failed" || result["errorCode"] != "interrupted" || result["finishedAt"] == nil {
			t.Fatalf("%s left a blocking run: %v", mode, result)
		}
		start := time.Now()
		answer := awaitTask(t, a, nativeID)
		t.Logf("%s: Studio interrupted, native %s succeeded after %s", mode, answer["source"], time.Since(start).Round(time.Millisecond))
		if time.Since(start) > 5*time.Second || answer["source"] != map[string]string{"stop": "manual", "crash": "schedule"}[mode] || a.State().PID != 0 {
			t.Fatal(mode, answer)
		}
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM scheduled_task_runs").Scan(&count); err != nil || count != 4 {
		t.Fatal("unexpected runs", count, err)
	}
}

func TestServiceBrowser(t *testing.T) {
	if os.Getenv("BQ_SERVICE_UI") == "" {
		t.Skip("requires built frontend, headless browser and a tiny synthetic GGUF")
	}
	file, dir := os.Getenv("BQ_NATIVE_FIXTURE"), os.Getenv("BQ_NATIVE_ENGINE")
	if file == "" || dir == "" || os.Getenv("BQ_NATIVE_STUDIO") != "1" {
		t.Fatal("missing test fixture")
	}
	t.Setenv("HOME", t.TempDir())
	a := localApp(t, t.TempDir(), studio.Config{LlamaDir: dir, Python: os.Getenv("BQTRAIN_PYTHON")})
	call(t, a, "/api/inference/load", "POST", data{"model_path": file, "max_seq_length": 512})
	call(t, a, "/api/chat/threads", "POST", data{"id": "test", "title": "test", "modelType": "base", "createdAt": 1, "settings": data{"maxTokens": 8, "temperature": 0}})
	base := a.State().Base
	pid := parse(t, call(t, a, "/api/inference/status", "GET", nil))["pid"]
	serviceBrowser(t, a, nil)
	if a.State().PID != 0 || a.State().Base != base || parse(t, call(t, a, "/api/inference/status", "GET", nil))["pid"] != pid {
		t.Fatal("native model or gateway changed")
	}
}

func TestTaskStudioBrowser(t *testing.T) {
	if os.Getenv("BQ_SERVICE_UI") == "" {
		t.Skip("requires built frontend and headless browser")
	}
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	// Use a disposable launcher and loopback policy service, never a real
	// Python installation, tool, model or notification.
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth/login":
			fmt.Fprint(w, `{"access_token":"fixture","refresh_token":"fixture"}`)
		case "/api/chat/projects":
			fmt.Fprint(w, `{"projects":[]}`)
		case "/api/chat/threads":
			fmt.Fprint(w, `{"threads":[]}`)
		case "/api/providers/", "/api/mcp/servers/":
			fmt.Fprint(w, `[]`)
		case "/api/scheduled-tasks":
			fmt.Fprint(w, `{"tasks":[{"id":"remote","title":"external","prompt":"synthetic","status":"active","requiresStudio":true,"model":"external::fixture","schedule":{"kind":"daily","time":"09:00"}}],"computerUseUnavailable":null}`)
		case "/api/scheduled-tasks/runs":
			fmt.Fprint(w, `{"runs":[],"activeRuns":0,"now":1}`)
		default:
			fmt.Fprint(w, `{}`)
		}
	}))
	defer mock.Close()
	fixture := filepath.Join(root, "fixture")
	port := strings.TrimPrefix(mock.URL, "http://127.0.0.1:")
	if err := os.WriteFile(fixture, []byte("#!/bin/sh\necho BQTRAIN_PORT="+port+"\nexec /bin/sleep 90\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a := localApp(t, root, studio.Config{Python: fixture, Tools: false})
	for _, task := range []data{{"title": "native"}, {"title": "external", "model": "external::fixture"},
		{"title": "blocked", "tools": []string{"web_search"}}, {"title": "paused", "model": "adapter", "enabled": false}} {
		task["schedule"], task["timezone"] = data{"kind": "hourly", "hours": 24}, "UTC"
		task["prompt"], task["notify"] = "synthetic", "none"
		taskPost(t, a, "", task, 201)
	}
	remote := remoteApp(t, t.TempDir(), mock.URL, "fixture", "fixture")
	serviceBrowser(t, a, remote)
	if runs := parse(t, call(t, a, "/api/scheduled-tasks/runs?since=0", "GET", nil)); runs["activeRuns"] != float64(0) || len(runs["runs"].([]any)) != 0 {
		t.Fatal("unexpected task execution", runs)
	}
}

func serviceBrowser(t *testing.T, a, remote *App) {
	t.Helper()
	base := a.State().Base
	mode := "services"
	if remote != nil {
		mode = "task-studio"
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "scripts/smoke_services.cjs", mode)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	scan := bufio.NewScanner(out)
	for scan.Scan() {
		var err error
		current := a
		switch scan.Text() {
		case "state":
		case "remote":
			if remote == nil {
				t.Fatal("unexpected remote state request")
			}
			current = remote
		case "start":
			err = a.StartStudio()
		case "stop":
			a.mu.Lock()
			l, p := a.local, a.proc
			done := l.exited
			a.mu.Unlock()
			if p == nil {
				t.Fatal("no process")
			}
			err = a.stopManaged(l, p, done)
		default:
			t.Fatal("unknown desktop method")
		}
		if err != nil {
			t.Fatal(err, a.Logs())
		}
		if e := json.NewEncoder(in).Encode(current.State()); e != nil {
			t.Fatal(e)
		}
	}
	e := cmd.Wait()
	log := strings.ReplaceAll(stderr.String(), base, "gateway")
	if remote != nil {
		log = strings.ReplaceAll(log, remote.State().Base, "remote-gateway")
	}
	t.Log(log)
	if e != nil {
		t.Fatal(e)
	}
}
