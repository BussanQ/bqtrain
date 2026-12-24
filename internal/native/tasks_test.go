package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

func TestTaskCalendar(t *testing.T) {
	stamp := func(v string) int64 {
		d, e := time.Parse(time.RFC3339, v)
		if e != nil {
			t.Fatal(e)
		}
		return d.UnixMilli()
	}
	for _, tt := range []struct {
		zone, after, want string
		plan              M
	}{
		{"America/New_York", "2026-03-08T06:00:00Z", "2026-03-08T07:30:00Z", M{"kind": "daily", "time": "02:30"}},
		{"America/New_York", "2026-11-01T00:00:00Z", "2026-11-01T05:30:00Z", M{"kind": "daily", "time": "01:30"}},
		{"Asia/Shanghai", "2026-02-01T00:00:00Z", "2026-02-28T01:00:00Z", M{"kind": "monthly", "day": 31, "time": "09:00"}},
		{"UTC", "2026-01-03T12:00:00Z", "2026-01-12T09:00:00Z", M{"kind": "weekly", "days": []int{1}, "every": 2, "start": "2025-12-29", "time": "09:00"}},
		{"UTC", "2026-01-05T09:10:00Z", "2026-01-05T12:00:00Z", M{"kind": "hourly", "hours": 3, "between": []string{"09:00", "12:00"}, "days": []int{1}}},
		{"UTC", "2026-01-01T09:00:00Z", "2026-01-01T10:00:00Z", M{"kind": "once", "at": "2026-01-01T10:00"}},
	} {
		got, e := nextTime(M{"timezone": tt.zone, "schedule": tt.plan}, stamp(tt.after), 0)
		if e != nil || got != stamp(tt.want) {
			t.Fatalf("%v: %v %v", tt, got, e)
		}
	}
	if n, e := nextTime(M{"timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}, 13200000, 3600000); e != nil || n != int64(14400000) {
		t.Fatal(n, e)
	}
	for _, v := range []M{{"kind": "hourly", "hours": 0}, {"kind": "daily", "time": "25:00"}, {"kind": "weekly", "time": "12:00", "days": []int{8}}, {"kind": "daily", "time": "02:00", "every": 0}} {
		if _, e := nextTime(M{"timezone": "UTC", "schedule": v}, 0, 0); e == nil {
			t.Fatal(v)
		}
	}
}

func TestTaskCivilTransition(t *testing.T) {
	for _, tc := range []struct{ zone, local, utc string }{
		{"America/New_York", "2026-03-08T09:00", "2026-03-08T13:00:00Z"},
		{"America/New_York", "2026-03-09T09:00", "2026-03-09T13:00:00Z"},
		{"America/New_York", "2026-03-09T15:00", "2026-03-09T19:00:00Z"},
		{"Europe/London", "2026-03-29T09:00", "2026-03-29T08:00:00Z"},
		{"America/New_York", "2026-03-08T02:30", "2026-03-08T07:30:00Z"},
		{"America/New_York", "2026-11-01T01:30", "2026-11-01T05:30:00Z"},
		{"America/New_York", "2026-11-01T09:00", "2026-11-01T14:00:00Z"},
	} {
		want, err := time.Parse(time.RFC3339, tc.utc)
		if err != nil {
			t.Fatal(err)
		}
		for _, plan := range []M{{"kind": "once", "at": tc.local}, {"kind": "daily", "time": tc.local[11:]}} {
			got, err := nextTime(M{"timezone": tc.zone, "schedule": plan}, want.Add(-2*time.Hour).UnixMilli(), 0)
			if err != nil || got != want.UnixMilli() {
				t.Errorf("%s %s %s: got %v (%v), want %d", tc.zone, tc.local, plan["kind"], got, err, want.UnixMilli())
			}
		}
	}
}

func taskAPI(t *testing.T, s *Service, method, path string, body M, want int) M {
	t.Helper()
	raw := ""
	if body != nil {
		raw = encode(body)
	}
	req := httptest.NewRequest(method, "/api/scheduled-tasks"+path, strings.NewReader(raw))
	rec := httptest.NewRecorder()
	if !s.Handle(rec, req, nil, 0) || rec.Code != want {
		t.Fatalf("%s %s %d %s", method, path, rec.Code, rec.Body)
	}
	v := M{}
	if rec.Body.Len() > 0 {
		if e := json.Unmarshal(rec.Body.Bytes(), &v); e != nil {
			t.Fatal(e)
		}
	}
	return v
}

func TestTaskRequirements(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	q := &taskScheduler{service: s, wake: make(chan struct{}, 1)}
	s.scheduler = q
	if _, err := s.db.Exec(`INSERT INTO chat_projects(id,name,root_path,created_at,updated_at)
 VALUES('folder','test','synthetic',1,1),('plain','plain',NULL,1,1)`); err != nil {
		t.Fatal(err)
	}
	if err := putThread(s.db, M{"id": "thread", "title": "test", "modelType": "base", "projectId": "folder", "createdAt": 1}); err != nil {
		t.Fatal(err)
	}
	check := func(draft M, studio, blocked bool) M {
		t.Helper()
		info := taskAPI(t, s, "POST", "/requirements", draft, 200)
		if info["requiresStudio"] != studio || (str(info, "studioReason") != "") != studio ||
			(str(info, "blockedReason") != "") != blocked || len(q.wake) != 0 {
			t.Fatal(draft, info)
		}
		return info
	}
	for _, draft := range []M{{}, {"model": "tiny.gguf"}, {"model": "repo/model:Q4_K_M"}, {"projectId": "plain"}, {"studioContext": true}} {
		check(draft, false, false)
	}
	for _, draft := range []M{{"model": "external::test"}, {"model": "repo/adapter"}, {"projectId": "folder"}, {"threadId": "thread"},
		{"tools": []string{"code"}}, {"skills": "*"}, {"mcpServerIds": []string{"test"}}, {"access": "full", "tools": []string{"computer"}}} {
		check(draft, true, false)
	}
	s.cfg.StudioInference = true
	check(M{}, true, false)
	s.models = []*server{{id: "resident"}}
	check(M{}, false, false)
	check(M{"model": "resident"}, false, false)
	if err := s.set("learned_memory_enabled", true); err != nil {
		t.Fatal(err)
	}
	check(M{"model": "tiny.gguf"}, true, false)
	if err := s.set("learned_memory_enabled", false); err != nil {
		t.Fatal(err)
	}
	s.cfg.Tools = false
	check(M{"skills": "*"}, true, true)
	check(M{"mcpServerIds": []string{"test"}}, true, true)
	info := check(M{"tools": []string{"web_search"}}, true, true)
	if q.initialized {
		t.Fatal("preview initialized task storage")
	}
	taskAPI(t, s, "POST", "", M{"access": "full"}, 403)
	if got := taskAPI(t, s, "GET", "", nil, 200); len(list(got["tasks"])) != 0 {
		t.Fatal("preview saved tasks")
	}
	saved := taskAPI(t, s, "POST", "", M{"title": "test", "prompt": "test", "notify": "none", "timezone": "UTC",
		"schedule": M{"kind": "hourly", "hours": 1}, "tools": []string{"web_search"}}, 201)
	for k, v := range info {
		if saved[k] != v {
			t.Fatal(saved, info)
		}
	}
}

func TestTaskLifecycle(t *testing.T) {
	s := testService(t)
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) == 1 {
			entered <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	s.models = []*server{{id: "mock.gguf", base: srv.URL, alias: "safe"}}
	s.StartScheduler(func() (bool, string) { return true, "" })
	create := M{"title": "test", "prompt": "test", "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}, "archiveSuccessful": true}
	a := taskAPI(t, s, "POST", "", create, 201)
	path := "/" + str(a, "id")
	next := a["nextRunAt"]
	if b := taskAPI(t, s, "PATCH", path, M{"title": "rename"}, 200); b["nextRunAt"] != next {
		t.Fatal(b)
	}
	taskAPI(t, s, "PATCH", path, M{"enabled": false}, 200)
	taskAPI(t, s, "POST", path+"/run", nil, 202)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no generation")
	}
	if !s.Busy() {
		t.Fatal("exit guard missed run")
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 409)
	close(release)
	var history M
	for range 200 {
		history = taskAPI(t, s, "GET", "/runs?since=0", nil, 200)
		if num(history, "activeRuns") == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(list(history["runs"])) != 1 || obj(list(history["runs"])[0])["status"] != "succeeded" {
		t.Fatal(history)
	}
	threadID := str(obj(list(history["runs"])[0]), "threadId")
	if records, e := rows(s.db, messages+ordered, threadID); e != nil || len(records) != 2 || !strings.Contains(encode(records), "scheduledTask") {
		t.Fatal(records, e)
	}
	if a := taskAPI(t, s, "PATCH", path, M{"enabled": true}, 200); a["status"] != "active" {
		t.Fatal(a)
	}
	taskAPI(t, s, "PATCH", path, M{"access": "full"}, 403)
	taskAPI(t, s, "PATCH", path, M{"tools": []string{"web_search"}}, 200)
	taskAPI(t, s, "POST", path+"/run", M{}, 202)
	time.Sleep(80 * time.Millisecond)
	if a := taskAPI(t, s, "GET", path, nil, 200); a["requiresStudio"] != true || obj(a["lastRun"])["status"] != "queued" || calls.Load() != 1 {
		t.Fatal(a)
	}
	taskAPI(t, s, "DELETE", path, nil, 204)
	if h := taskAPI(t, s, "GET", "/runs?since=0", nil, 200); len(list(h["runs"])) != 0 || num(h, "activeRuns") != 0 {
		t.Fatal(h)
	}
	if records, e := rows(s.db, messages+ordered, threadID); e != nil || len(records) != 2 {
		t.Fatal(records, e)
	}
}

func TestTaskLegacyAndConcurrency(t *testing.T) {
	root := t.TempDir()
	newService := func() *Service {
		s, e := New(t.Context(), root, studio.Config{}, func(line string) { t.Log(line) })
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	a := newService()
	_, e := a.db.Exec(`CREATE TABLE scheduled_tasks(id TEXT PRIMARY KEY,owner_subject TEXT NOT NULL,title TEXT NOT NULL,prompt TEXT NOT NULL,schedule_json TEXT NOT NULL,timezone TEXT NOT NULL,enabled INTEGER NOT NULL,next_run_at INTEGER,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,web_search INTEGER DEFAULT 0);
 INSERT INTO scheduled_tasks VALUES('legacy','unsloth','synthetic','test','{"kind":"hourly","hours":1}','UTC',1,3600000,1,1,0),('tools','unsloth','safe','test','{"kind":"hourly","hours":1}','UTC',0,NULL,1,1,1);
 CREATE TABLE scheduled_task_runs(id TEXT PRIMARY KEY,task_id TEXT NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE,source TEXT NOT NULL,status TEXT NOT NULL,scheduled_for INTEGER,created_at INTEGER NOT NULL,started_at INTEGER,finished_at INTEGER,heartbeat_at INTEGER,worker_id TEXT,thread_id TEXT,model TEXT,error_code TEXT,error TEXT);
 INSERT INTO scheduled_task_runs(id,task_id,source,status,created_at,finished_at) VALUES('prev','legacy','manual','succeeded',2,4)`)
	if e != nil {
		t.Fatal(e)
	}
	b := newService()
	var n atomic.Int32
	var wg sync.WaitGroup
	for _, s := range []*Service{a, b} {
		q := &taskScheduler{service: s, worker: randomID()}
		wg.Go(func() {
			if err := q.ready(); err != nil {
				t.Error(err)
				return
			}
			task, run, e := q.claim(13200000, "")
			if e != nil {
				t.Error(e)
			}
			if run != nil {
				n.Add(1)
				if task["id"] != "legacy" {
					t.Error(task)
				}
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 {
		t.Fatal(n.Load())
	}
	a.Close()
	b.Close()
	c := newService()
	defer c.Close()
	q := &taskScheduler{service: c, worker: "new"}
	if e = q.ready(); e != nil {
		t.Fatal(e)
	}
	if _, run, e := q.claim(13400000, ""); e != nil || run != nil {
		t.Fatal(run, e)
	}
	h, e := rows(c.db, "SELECT * FROM scheduled_task_runs ORDER BY created_at")
	if e != nil || len(h) != 2 || h[0]["id"] != "prev" || h[1]["error_code"] != "interrupted" {
		t.Fatal(h, e)
	}
	v, e := one(c.db, "SELECT tools_json, max_run_minutes FROM scheduled_tasks WHERE id='tools'")
	if e != nil || encode(v["tools"]) != `["web_search"]` || num(v, "max_run_minutes") != 360 {
		t.Fatal(v, e)
	}
}

func TestTaskStudioExitIsolation(t *testing.T) {
	s := testService(t)
	// No polling loop: inspect the exact rows affected by the exit transaction.
	q := &taskScheduler{service: s}
	s.scheduler = q
	task := taskAPI(t, s, "POST", "", M{"title": "test", "prompt": "test", "notify": "none", "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}, 201)
	q.wake = make(chan struct{}, 1)
	for _, row := range []struct{ id, worker, reservation, original string }{
		{"reserved", "bq-studio-old", "", ""},
		{"taken", "python", "bq-studio-old", "python"},
		{"new", "bq-studio-old-new", "", ""},
		{"other", "python", "bq-studio-other", "python"},
		{"go", "bq-go-live", "", ""},
		{"reassigned", "different", "bq-studio-old", "python"},
		{"completed", "python", "bq-studio-old", "python"},
	} {
		if _, err := s.db.Exec(`INSERT INTO scheduled_task_runs(id,task_id,source,status,created_at,worker_id)
 VALUES(?,?,'manual','running',?,?)`, row.id, task["id"], now(), row.worker); err != nil {
			t.Fatal(err)
		}
		if row.reservation != "" {
			if _, err := s.db.Exec("INSERT INTO bq_studio_handoffs(run_id,reservation,worker_id) VALUES(?,?,?)", row.id, row.reservation, row.original); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err := s.db.Exec("UPDATE scheduled_task_runs SET status='succeeded',finished_at=123 WHERE id='completed'"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.StudioExited("bq-studio-old"); err != nil {
			t.Fatal(err)
		}
		select {
		case <-q.wake:
		default:
			t.Fatal("scheduler not woken")
		}
	}
	got, err := rows(s.db, taskRuns+runTable)
	if err != nil || len(got) != 7 {
		t.Fatal(got, err)
	}
	for _, run := range got {
		switch run["id"] {
		case "reserved", "taken":
			if run["status"] != "failed" || run["errorCode"] != "interrupted" || run["finishedAt"] == nil {
				t.Fatal(run)
			}
		case "completed":
			if run["status"] != "succeeded" || num(run, "finishedAt") != 123 {
				t.Fatal(run)
			}
		default:
			if run["status"] != "running" || run["finishedAt"] != nil {
				t.Fatal(run)
			}
		}
	}
	remaining, err := rows(s.db, "SELECT reservation FROM bq_studio_handoffs")
	if err != nil || len(remaining) != 1 || remaining[0]["reservation"] != "bq-studio-other" {
		t.Fatal(remaining, err)
	}
}

func TestTaskStudioClaimDuringExit(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	q := &taskScheduler{service: s}
	s.scheduler = q
	task := taskAPI(t, s, "POST", "", M{"title": "test", "prompt": "test", "tools": []string{"web_search"}, "notify": "none", "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}, 201)
	path := "/" + str(task, "id")
	taskAPI(t, s, "POST", path+"/run", nil, 202)
	// An old snapshot must not publish work after the old process exited.
	q.access = func() (bool, string) { return true, "new" }
	if _, _, err := q.claim(now(), "old"); err != nil {
		t.Fatal(err)
	}
	if run := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"]); run["status"] != "queued" {
		t.Fatal(run)
	}
	// Stop the new process between its final access check and claim commit.
	// The exit must serialize after that transaction and see the reservation.
	entered, release := make(chan struct{}), make(chan struct{})
	q.access = func() (bool, string) {
		close(entered)
		<-release
		return true, "new"
	}
	claimed, exited := make(chan error, 1), make(chan error, 1)
	go func() {
		_, _, err := q.claim(now(), "new")
		claimed <- err
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("claim never rechecked the process")
	}
	go func() { exited <- s.StudioExited("new") }()
	close(release)
	if err := <-claimed; err != nil {
		t.Fatal(err)
	}
	if err := <-exited; err != nil {
		t.Fatal(err)
	}
	if run := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"]); run["errorCode"] != "interrupted" {
		t.Fatal(run)
	}
}

func TestTaskTimerRestart(t *testing.T) {
	root := t.TempDir()
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"content":"scheduled"}}]}`)
	}))
	defer mock.Close()
	// Seed an overdue, enabled task in the legacy table. Do not manually enqueue it.
	start := func() *Service {
		s, e := New(t.Context(), root, studio.Config{}, func(line string) { t.Log(line) })
		if e != nil {
			t.Fatal(e)
		}
		s.models = []*server{{id: "fixture.gguf", base: mock.URL, alias: "fixture"}}
		s.StartScheduler(func() (bool, string) { return true, "" })
		return s
	}
	s := start()
	task := taskAPI(t, s, "POST", "", M{"title": "timed", "prompt": "test", "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 1}}, 201)
	s.Close()
	db, e := openDB(root + "/studio/studio.db")
	if e != nil {
		t.Fatal(e)
	}
	due := now() - 3*3600000 - 12345
	_, e = db.Exec("UPDATE scheduled_tasks SET next_run_at=? WHERE id=?", due, task["id"])
	db.Close()
	if e != nil {
		t.Fatal(e)
	}
	s = start()
	defer func() { s.Close() }()
	for i := 0; i < 100; i++ {
		h := taskAPI(t, s, "GET", "/runs?since=0", nil, 200)
		if len(list(h["runs"])) == 1 {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	got := taskAPI(t, s, "GET", "/"+str(task, "id"), nil, 200)
	run := obj(got["lastRun"])
	if run["source"] != "schedule" || run["status"] != "succeeded" || int64(num(run, "scheduledFor")) != due || int64(num(got, "nextRunAt")) != due+4*3600000 {
		t.Fatal(got)
	}
	s.Close()
	s = start()
	s.scheduler.signal()
	time.Sleep(200 * time.Millisecond)
	if calls.Load() != 1 {
		t.Fatal("duplicate execution", calls.Load())
	}
}
