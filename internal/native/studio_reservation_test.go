package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

const studioReservation = "bq-studio-fixture"

// No scheduler loop, Studio server or executor. Run the actual Python poll
// in a second SQLite process with a barrier at either side of its write lock.
func studioPoll(t *testing.T, s *Service, reservation, mode string, paused func()) any {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires Python 3 with sqlite3")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, python, "-I", "-B", "testdata/studio_poll.py", filepath.Join(s.root, "studio", "studio.db"), reservation, mode)
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	scan := bufio.NewScanner(out)
	var response M
	for scan.Scan() {
		if scan.Text() == "paused" && paused != nil {
			paused()
			fmt.Fprintln(in, "resume")
			paused = nil
			continue
		}
		if e := json.Unmarshal(scan.Bytes(), &response); e != nil {
			t.Fatal(e)
		}
	}
	if err = cmd.Wait(); err != nil || response == nil || paused != nil {
		t.Fatal(err, stderr.String(), scan.Err(), response)
	}
	return response["result"]
}

func reserveStudio(t *testing.T, timed bool) (*Service, string, string) {
	t.Helper()
	s := testService(t)
	s.cfg.Tools = true
	q := &taskScheduler{service: s, worker: "bq-go-fixture", wake: make(chan struct{}, 1), access: func() (bool, string) { return true, studioReservation }}
	s.scheduler = q
	task := taskAPI(t, s, "POST", "", M{"title": "fixture", "prompt": "original", "model": "fixture.gguf", "tools": []string{"code"}, "enabled": timed, "timezone": "UTC", "schedule": M{"kind": "hourly", "hours": 3}}, 201)
	id := str(task, "id")
	if timed {
		if _, err := s.db.Exec("UPDATE scheduled_tasks SET next_run_at=? WHERE id=?", now()-5000, id); err != nil {
			t.Fatal(err)
		}
	} else {
		taskAPI(t, s, "POST", "/"+id+"/run", M{"loadModel": true}, 202)
	}
	if task, run, err := q.claim(now(), studioReservation); err != nil || task != nil || run != nil {
		t.Fatal(task, run, err)
	}
	row, err := one(s.db, "SELECT id FROM scheduled_task_runs WHERE task_id=? AND worker_id=? AND status='running'", id, studioReservation)
	if err != nil {
		t.Fatal(err)
	}
	return s, "/" + id, str(row, "id")
}

func studioPatch(s *Service, path string, body M) *httptest.ResponseRecorder {
	req := httptest.NewRequest("PATCH", "/api/scheduled-tasks"+path, strings.NewReader(encode(body)))
	w := httptest.NewRecorder()
	if !s.Handle(w, req, &studio.Client{}, 1) {
		panic("unexpected delegation")
	}
	return w
}

func checkReservation(t *testing.T, s *Service, rid, status, worker string, pending, handoffs int) {
	t.Helper()
	row, err := one(s.db, `SELECT status,worker_id,finished_at,error_code,
 (SELECT count(*) FROM bq_studio_pending WHERE run_id=r.id) pending,
 (SELECT count(*) FROM bq_studio_handoffs WHERE run_id=r.id) handoffs
 FROM scheduled_task_runs r WHERE id=?`, rid)
	if err != nil || row["status"] != status || row["worker_id"] != worker || num(row, "pending") != pending || num(row, "handoffs") != handoffs ||
		(status == "failed") != (row["finished_at"] != nil) {
		t.Fatal(row, err)
	}
}

func TestStudioReservationEdit(t *testing.T) {
	s, path, rid := reserveStudio(t, false)
	agentAPI(t, s, "PUT", "settings/web-search", M{"url": "http://127.0.0.1:1/fixture", "is_enabled": true}, 200)
	for _, allow := range []bool{true, false} {
		w := studioPatch(s, path, M{"nativeTools": true, "tools": []string{"web_search"}, "authorizeTools": allow})
		var result M
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || (result["toolGrant"] != "") != allow || (result["blockedReason"] == nil) != allow {
			t.Fatal(w.Code, w.Body)
		}
		checkReservation(t, s, rid, "failed", studioReservation, 0, 0)
	}
	taskAPI(t, s, "POST", path+"/run", M{}, 403)
	if got := studioPoll(t, s, studioReservation, "", nil); got != nil {
		t.Fatal(got)
	}
	taskAPI(t, s, "PATCH", path, M{"nativeTools": false}, 200)
	taskAPI(t, s, "PATCH", path, M{"tools": []string{"code"}}, 200)
	if got := studioPoll(t, s, studioReservation, "", nil); got != nil {
		t.Fatal(got)
	}
	if err := s.StudioExited(studioReservation); err != nil {
		t.Fatal(err)
	}
	last := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"])
	if last["id"] != rid || last["errorCode"] != "task_changed" {
		t.Fatal(last)
	}
	taskAPI(t, s, "POST", path+"/run", nil, 202)
}

func TestStudioReservationInterleaving(t *testing.T) {
	t.Run("save after poll read", func(t *testing.T) {
		s, path, rid := reserveStudio(t, false)
		got := studioPoll(t, s, studioReservation, "before-lock", func() {
			w := studioPatch(s, path, M{"nativeTools": true, "tools": []string{"web_search"}, "authorizeTools": false})
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			checkReservation(t, s, rid, "failed", studioReservation, 0, 0)
		})
		if got != nil {
			t.Fatal(got)
		}
		checkReservation(t, s, rid, "failed", studioReservation, 0, 0)
	})
	t.Run("another poll already claimed", func(t *testing.T) {
		s, _, rid := reserveStudio(t, false)
		got := studioPoll(t, s, studioReservation, "before-lock", func() {
			claim := list(studioPoll(t, s, studioReservation, "", nil))
			if len(claim) != 2 || obj(claim[1])["id"] != rid {
				t.Fatal(claim)
			}
		})
		if got != nil {
			t.Fatal("duplicate claim", got)
		}
		checkReservation(t, s, rid, "running", "mock-worker", 0, 1)
	})
	t.Run("save waits for handoff", func(t *testing.T) {
		s, path, rid := reserveStudio(t, false)
		if got := studioPoll(t, s, "other", "", nil); got != nil {
			t.Fatal(got)
		}
		if got := studioPoll(t, s, studioReservation, "member", nil); got != "member" {
			t.Fatal(got)
		}
		checkReservation(t, s, rid, "running", studioReservation, 1, 0)
		done := make(chan *httptest.ResponseRecorder, 1)
		got := studioPoll(t, s, studioReservation, "before-commit", func() {
			go func() {
				done <- studioPatch(s, path, M{"prompt": "new", "nativeTools": true, "tools": []string{"web_search"}, "authorizeTools": false})
			}()
			deadline := time.After(2 * time.Second)
			for s.db.Stats().InUse == 0 {
				select {
				case <-done:
					t.Fatal("editor committed while Python held writer lock")
				case <-deadline:
					t.Fatal("editor did not start")
				case <-time.After(time.Millisecond):
				}
			}
		})
		if w := <-done; w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		claim := list(got)
		if len(claim) != 2 || obj(claim[0])["prompt"] != "original" || num(obj(claim[0]), "bq_native_tools") != 0 || obj(claim[1])["id"] != rid || obj(claim[1])["worker_id"] != "mock-worker" {
			t.Fatal(got)
		}
		taskAPI(t, s, "POST", path+"/run", M{}, 403)
		taskAPI(t, s, "PATCH", path, M{"title": "edited after handoff"}, 200)
		if got := studioPoll(t, s, studioReservation, "", nil); got != nil {
			t.Fatal(got)
		}
		if err := s.StudioExited("other"); err != nil {
			t.Fatal(err)
		}
		checkReservation(t, s, rid, "running", "mock-worker", 0, 1)
		if err := s.StudioExited(studioReservation); err != nil {
			t.Fatal(err)
		}
		checkReservation(t, s, rid, "failed", "mock-worker", 0, 0)
	})
}

func TestStudioReservationSchedule(t *testing.T) {
	s, path, rid := reserveStudio(t, true)
	row, err := one(s.db, `SELECT scheduled_for,next_run_at FROM scheduled_task_runs JOIN scheduled_tasks ON task_id=scheduled_tasks.id WHERE scheduled_task_runs.id=?`, rid)
	if err != nil || num(row, "next_run_at")-num(row, "scheduled_for") != 3*3600000 {
		t.Fatal(row, err)
	}
	// Studio may edit directly. Use unchanged timestamps and change back
	// before commit, so updated_at or a final field comparison is insufficient.
	const edits = "UPDATE scheduled_tasks SET prompt='changed';UPDATE scheduled_tasks SET prompt='original'"
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(edits); err != nil {
		tx.Rollback()
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	checkReservation(t, s, rid, "running", studioReservation, 1, 0)
	if _, err = s.db.Exec("BEGIN IMMEDIATE;" + edits + ";COMMIT"); err != nil {
		t.Fatal(err)
	}
	checkReservation(t, s, rid, "failed", studioReservation, 0, 0)
	if got := studioPoll(t, s, studioReservation, "", nil); got != nil {
		t.Fatal(got)
	}
	if _, _, err = s.scheduler.claim(now(), studioReservation); err != nil {
		t.Fatal(err)
	}
	task := taskAPI(t, s, "GET", path, nil, 200)
	if num(task, "nextRunAt") != num(row, "next_run_at") || obj(task["lastRun"])["id"] != rid {
		t.Fatal(task)
	}
	// The expired occurrence is not retried. The next due occurrence can
	// still be handed off exactly once, and its schedule advances just once.
	next := int64(num(task, "nextRunAt"))
	if _, _, err = s.scheduler.claim(next, studioReservation); err != nil {
		t.Fatal(err)
	}
	claim := list(studioPoll(t, s, studioReservation, "", nil))
	if len(claim) != 2 || obj(claim[1])["source"] != "schedule" || int64(num(obj(claim[1]), "scheduled_for")) != next {
		t.Fatal(claim)
	}
	if got := studioPoll(t, s, studioReservation, "", nil); got != nil {
		t.Fatal(got)
	}
	if n := num(taskAPI(t, s, "GET", path, nil, 200), "nextRunAt"); int64(n) != next+3*3600000 {
		t.Fatal(n)
	}
	newID := str(obj(claim[1]), "id")
	checkReservation(t, s, newID, "running", "mock-worker", 0, 1)
	if _, err = s.db.Exec("UPDATE scheduled_task_runs SET status='succeeded',finished_at=? WHERE id=?", now(), newID); err != nil {
		t.Fatal(err)
	}
	if err = s.StudioExited(studioReservation); err != nil {
		t.Fatal(err)
	}
	if last := obj(taskAPI(t, s, "GET", path, nil, 200)["lastRun"]); last["status"] != "succeeded" || last["id"] != newID {
		t.Fatal(last)
	}
}

func TestStudioReservationPollGuards(t *testing.T) {
	for _, tc := range []struct{ name, mutation string }{
		{"owner", "UPDATE scheduled_tasks SET owner_subject='member'"},
		{"native", "UPDATE scheduled_tasks SET bq_native_tools=1"},
		{"grant", "UPDATE scheduled_tasks SET bq_tool_grant='stale'"},
		{"book", "UPDATE scheduled_tasks SET bq_knowledge_id='bqk-fixture'"},
		{"knowledge tool", `UPDATE scheduled_tasks SET tools_json='["search_knowledge_base"]'`},
		{"connector", `UPDATE scheduled_tasks SET mcp_server_ids_json='["bqm-fixture"]'`},
		{"version", "UPDATE scheduled_tasks SET updated_at=updated_at+1"},
		{"unbound", "DELETE FROM bq_studio_pending"},
		{"changed run", "UPDATE scheduled_task_runs SET allow_model_load=0"},
		{"expired", "UPDATE scheduled_task_runs SET heartbeat_at=1"},
		{"disabled", ""},
		{"conversion", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, rid := reserveStudio(t, false)
			// Simulate inconsistent legacy rows in this disposable DB so
			// the Python checks run independently of save-time invalidation.
			if _, err := s.db.Exec("DROP TRIGGER bq_invalidate_studio_pending;" + tc.mutation); err != nil {
				t.Fatal(err)
			}
			if got := studioPoll(t, s, studioReservation, tc.name, nil); got != nil {
				t.Fatal(got)
			}
			checkReservation(t, s, rid, "failed", studioReservation, 0, 0)
		})
	}
}

func TestStudioReservationLegacy(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	// Legacy Studio represented search as a flag and has no grant columns.
	if _, err := s.db.Exec(`CREATE TABLE scheduled_tasks(id TEXT PRIMARY KEY,owner_subject TEXT NOT NULL,title TEXT NOT NULL,prompt TEXT NOT NULL,schedule_json TEXT NOT NULL,timezone TEXT NOT NULL,enabled INTEGER NOT NULL,next_run_at INTEGER,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,web_search INTEGER DEFAULT 0);
 INSERT INTO scheduled_tasks VALUES('old','unsloth','synthetic','fixture','{"kind":"hourly","hours":1}','UTC',0,NULL,1,1,1)`); err != nil {
		t.Fatal(err)
	}
	s.scheduler = &taskScheduler{service: s, wake: make(chan struct{}, 1), access: func() (bool, string) { return true, studioReservation }}
	run := taskAPI(t, s, "POST", "/old/run", M{}, 202)
	if _, _, err := s.scheduler.claim(now(), studioReservation); err != nil {
		t.Fatal(err)
	}
	claim := list(studioPoll(t, s, studioReservation, "", nil))
	if len(claim) != 2 || obj(claim[0])["tools_json"] != `["web_search"]` || obj(claim[1])["id"] != run["id"] {
		t.Fatal(claim)
	}
	checkReservation(t, s, str(run, "id"), "running", "mock-worker", 0, 1)
}
