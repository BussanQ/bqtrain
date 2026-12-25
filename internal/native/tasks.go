package native

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"bqtrain/internal/studio"
)

// Use the existing account database in place. The field list drives both
// additive migrations and the wire mapping, never a destructive table copy.
type taskField struct {
	key, col, decl string
	initial        any
}

var taskFields = []taskField{
	{"title", "title", "TEXT NOT NULL", nil}, {"prompt", "prompt", "TEXT NOT NULL", nil},
	{"schedule", "schedule_json", "TEXT NOT NULL", nil}, {"timezone", "timezone", "TEXT NOT NULL", nil},
	{"enabled", "enabled", "INTEGER NOT NULL DEFAULT 1", true},
	{"notify", "notify", "TEXT NOT NULL DEFAULT 'all'", "all"}, {"named", "named", "INTEGER NOT NULL DEFAULT 1", true},
	{"model", "model", "TEXT", nil}, {"reasoningEffort", "reasoning_effort", "TEXT", nil},
	{"allowModelLoad", "allow_model_load", "INTEGER NOT NULL DEFAULT 0", false},
	{"archiveSuccessful", "archive_successful", "INTEGER NOT NULL DEFAULT 0", false},
	{"projectId", "project_id", "TEXT", nil}, {"threadId", "thread_id", "TEXT", nil},
	{"mcpServerIds", "mcp_server_ids_json", "TEXT NOT NULL DEFAULT '[]'", []any{}},
	{"tools", "tools_json", "TEXT NOT NULL DEFAULT '[]'", []any{}}, {"skills", "skills_json", "TEXT", nil},
	{"access", "access", "TEXT NOT NULL DEFAULT 'sandboxed'", "sandboxed"},
	{"sandboxLevel", "sandbox_level", "TEXT NOT NULL DEFAULT 'high'", "high"},
	{"maxToolCalls", "max_tool_calls", "INTEGER NOT NULL DEFAULT 50", 50},
	{"maxRunMinutes", "max_run_minutes", "INTEGER NOT NULL DEFAULT 30", 30},
}

const taskRuns = `SELECT r.id,r.task_id taskId,r.source,r.status,r.scheduled_for scheduledFor,r.created_at createdAt,r.started_at startedAt,r.finished_at finishedAt,r.thread_id threadId,r.model,r.error_code errorCode,r.error`
const runTable = ` FROM scheduled_task_runs r `
const activeRun = `status IN ('queued','running')`

func taskSchema(db *sql.DB) error {
	tx, e := db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	schema := `CREATE TABLE IF NOT EXISTS scheduled_tasks(id TEXT NOT NULL PRIMARY KEY,owner_subject TEXT NOT NULL,next_run_at INTEGER,created_at INTEGER NOT NULL,updated_at INTEGER NOT NULL,web_search INTEGER NOT NULL DEFAULT 0`
	for _, f := range taskFields {
		schema += "," + f.col + " " + f.decl
	}
	_, e = tx.Exec(schema + `);
 CREATE TABLE IF NOT EXISTS scheduled_task_runs(
 id TEXT NOT NULL PRIMARY KEY,task_id TEXT NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE,source TEXT NOT NULL,status TEXT NOT NULL,scheduled_for INTEGER,created_at INTEGER NOT NULL,started_at INTEGER,finished_at INTEGER,heartbeat_at INTEGER,worker_id TEXT,thread_id TEXT REFERENCES chat_threads(id) ON DELETE SET NULL,model TEXT,error_code TEXT,error TEXT,allow_model_load INTEGER NOT NULL DEFAULT 0);
 CREATE TABLE IF NOT EXISTS bq_studio_handoffs(
 run_id TEXT PRIMARY KEY REFERENCES scheduled_task_runs(id) ON DELETE CASCADE,
 reservation TEXT NOT NULL,worker_id TEXT NOT NULL);
 CREATE INDEX IF NOT EXISTS idx_scheduled_tasks_next_run ON scheduled_tasks(next_run_at);
 CREATE INDEX IF NOT EXISTS bq_task_history ON scheduled_task_runs(task_id,created_at);
 CREATE INDEX IF NOT EXISTS bq_task_status ON scheduled_task_runs(status);
 `)
	if e != nil {
		return e
	}
	for table, fields := range map[string][]taskField{
		"scheduled_tasks":     append([]taskField{{"", "web_search", "INTEGER NOT NULL DEFAULT 0", nil}}, taskFields...),
		"scheduled_task_runs": {{"", "allow_model_load", "INTEGER NOT NULL DEFAULT 0", nil}},
		"chat_threads":        {{"", "scheduled_task_id", "TEXT", nil}},
	} {
		cols, e := rows(tx, "PRAGMA table_info("+table+")")
		if e != nil {
			return e
		}
		for _, f := range fields {
			if slices.ContainsFunc(cols, func(c M) bool { return c["name"] == f.col }) {
				continue
			}
			if _, e = tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + f.col + " " + f.decl); e != nil {
				return e
			}
			switch f.col {
			case "tools_json":
				_, e = tx.Exec(`UPDATE scheduled_tasks SET tools_json='["web_search"]' WHERE web_search=1`)
			case "max_run_minutes":
				_, e = tx.Exec("UPDATE scheduled_tasks SET max_run_minutes=360")
			}
			if e != nil {
				return e
			}
		}
	}
	return tx.Commit()
}

const taskStudioContext = `EXISTS(SELECT 1 FROM app_settings WHERE key='learned_memory_enabled' AND value_json='true') OR
 EXISTS(SELECT 1 FROM chat_projects p WHERE p.id IN (scheduled_tasks.project_id,
 (SELECT project_id FROM chat_threads WHERE id=scheduled_tasks.thread_id AND pair_id IS NULL))
 AND coalesce(p.root_path,'')<>'')`

func taskRows(tx *sql.Tx, where string, args ...any) ([]M, error) {
	sel := `SELECT id,next_run_at nextRunAt,created_at createdAt,updated_at updatedAt, ` + taskStudioContext + ` AS studioContext`
	for _, f := range taskFields {
		key := f.key
		if strings.HasSuffix(f.col, "_json") {
			key += "_json"
		}
		sel += "," + f.col + " " + key
	}
	tasks, e := rows(tx, sel+" FROM scheduled_tasks "+where, args...)
	for _, t := range tasks {
		for _, k := range []string{"enabled", "named", "allowModelLoad", "archiveSuccessful"} {
			t[k] = num(t, k) == 1
		}
		t["status"] = "active"
		if t["enabled"] != true {
			t["status"] = "paused"
		} else if t["nextRunAt"] == nil {
			t["status"] = "completed"
		}
		t["studioContext"] = num(t, "studioContext") == 1
		if t["threadId"] != nil {
			var found bool
			if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM chat_threads WHERE id=? AND pair_id IS NULL)", t["threadId"]).Scan(&found); e != nil {
				return nil, e
			}
			if !found {
				t["threadId"] = nil
			}
		}
	}
	return tasks, e
}
func (s *Service) taskSummary(tx *sql.Tx, t M) error {
	rr, e := rows(tx, taskRuns+runTable+"WHERE task_id=? ORDER BY created_at DESC,r.rowid DESC LIMIT 1", t["id"])
	if e != nil {
		return e
	}
	t["lastRun"] = nil
	if len(rr) > 0 {
		t["lastRun"] = rr[0]
	}
	maps.Copy(t, s.taskRequirements(tx, t))
	return nil
}

func (s *Service) taskRequirements(db reader, t M) M {
	reason := s.taskStudioReason(db, t)
	result := M{"requiresStudio": reason != "", "studioReason": reason}
	if s.taskBlocked(t) {
		result["blockedReason"] = "当前运行环境禁用了工具，请开启工具或移除工具、技能与连接器。"
	}
	return result
}

func taskActivity(tx *sql.Tx, q string) (M, error) {
	state, e := one(tx, `SELECT (SELECT COUNT(*) FROM scheduled_task_runs WHERE `+activeRun+`) activeRuns,MIN(next_run_at) nextRunAt FROM scheduled_tasks WHERE enabled=1`)
	if e != nil {
		return nil, e
	}
	state["now"], state["runs"], state["more"] = now(), []M{}, false
	if q != "" {
		since, e := strconv.ParseInt(q, 10, 64)
		if e != nil || since < 0 {
			return nil, errors.New("无效的时间游标")
		}
		runs, e := rows(tx, taskRuns+",t.title taskTitle,t.notify taskNotify,t.model taskModel"+runTable+`JOIN scheduled_tasks t ON t.id=r.task_id WHERE r.finished_at>=? ORDER BY r.finished_at,r.rowid LIMIT 201`, since)
		if e != nil {
			return nil, e
		}
		state["more"] = len(runs) > 200
		state["runs"] = runs[:min(len(runs), 200)]
	}
	return state, nil
}

var skillPattern = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$")

func validateTask(tx *sql.Tx, t, patch M) error {
	bad := errors.New("定时任务参数无效")
	for k, n := range map[string]int{"title": 120, "prompt": 20000, "model": 512, "projectId": 128, "threadId": 128} {
		if t[k] == nil && k != "title" && k != "prompt" {
			continue
		}
		v := str(t, k)
		if strings.TrimSpace(v) == "" || utf8.RuneCountInString(v) > n {
			return bad
		}
	}
	for k, allowed := range map[string][]string{"notify": {"all", "failures", "none"}, "reasoningEffort": {"off", "lowest", "highest", "minimal", "low", "medium", "high", "xhigh", "max"}, "access": {"sandboxed", "full"}, "sandboxLevel": {"high", "low"}} {
		if k == "reasoningEffort" && t[k] == nil {
			continue
		}
		if !slices.Contains(allowed, str(t, k)) {
			return bad
		}
	}
	for _, k := range []string{"enabled", "named", "allowModelLoad", "archiveSuccessful"} {
		if _, ok := t[k].(bool); !ok {
			return bad
		}
	}
	for k, limit := range map[string]int{"maxToolCalls": 200, "maxRunMinutes": 360} {
		if num(t, k) < 1 || num(t, k) > limit || encode(t[k]) != strconv.Itoa(num(t, k)) {
			return bad
		}
	}
	for _, k := range []string{"tools", "skills", "mcpServerIds"} {
		if k == "skills" && (t[k] == nil || t[k] == "*") {
			continue
		}
		values, ok := t[k].([]any)
		if !ok || len(values) > 64 || k == "skills" && len(values) == 0 {
			return bad
		}
		clean := []any{}
		for _, v := range values {
			id, ok := v.(string)
			if !ok || strings.TrimSpace(id) == "" || utf8.RuneCountInString(id) > 128 {
				return bad
			}
			if k == "skills" && (!skillPattern.MatchString(id) || strings.Contains(id, "--")) {
				return bad
			}
			if k == "tools" && !slices.Contains([]string{"computer", "code", "web_search"}, id) {
				return bad
			}
			if slices.Contains(clean, v) {
				if k == "mcpServerIds" {
					continue
				}
				return bad
			}
			clean = append(clean, v)
		}
		t[k] = clean
	}
	if slices.Contains(list(t["tools"]), any("computer")) && t["access"] != "full" {
		return errors.New("操作电脑需要完全访问权限")
	}
	for k, query := range map[string]string{"projectId": "SELECT id FROM chat_projects WHERE id=?", "threadId": "SELECT id FROM chat_threads WHERE id=? AND pair_id IS NULL"} {
		if patch[k] != nil {
			var id string
			if tx.QueryRow(query, t[k]).Scan(&id) != nil {
				return errors.New("关联项目或对话不存在")
			}
		}
	}
	return nil
}
func saveTask(tx *sql.Tx, t, changes M, create bool) error {
	timing := create
	for k, v := range changes {
		if !slices.ContainsFunc(taskFields, func(f taskField) bool { return f.key == k }) {
			return errors.New("不支持的任务字段 " + k)
		}
		if v == nil && !slices.Contains([]string{"threadId", "projectId", "model", "skills", "reasoningEffort"}, k) {
			if create {
				return errors.New("任务字段不能为空")
			}
			continue
		}
		if (k == "schedule" || k == "timezone" || k == "enabled") && !reflect.DeepEqual(v, t[k]) {
			timing = true
		}
		t[k] = v
	}
	if e := validateTask(tx, t, changes); e != nil {
		return e
	}
	if timing {
		next, e := nextTime(t, now(), 0)
		if e != nil {
			return e
		}
		if t["enabled"] != true {
			next = nil
		} else if next == nil {
			return errors.New("请选择未来的时间")
		}
		t["nextRunAt"] = next
	}
	cols := []string{"next_run_at", "updated_at"}
	values := []any{t["nextRunAt"], now()}
	for _, f := range taskFields {
		val := t[f.key]
		if val != nil && strings.HasSuffix(f.col, "_json") {
			val = encode(val)
		}
		cols = append(cols, f.col)
		values = append(values, val)
	}
	if create {
		_, e := tx.Exec("INSERT INTO scheduled_tasks(id,owner_subject,created_at,"+strings.Join(cols, ",")+") VALUES(?,'unsloth',?"+strings.Repeat(",?", len(cols))+")", append([]any{t["id"], now()}, values...)...)
		return e
	}
	_, e := tx.Exec("UPDATE scheduled_tasks SET "+strings.Join(cols, "=?,")+"=? WHERE id=?", append(values, t["id"])...)
	return e
}

func (s *Service) tasksHTTP(w http.ResponseWriter, r *http.Request, path string, c *studio.Client) bool {
	if s.scheduler == nil {
		fail(w, 503, errors.New("任务服务不可用"))
		return true
	}
	payload := M{}
	if r.Body != nil && r.Method != "GET" {
		data, e := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
		if e != nil || len(data) > 1<<20 || len(data) > 0 && (json.Unmarshal(data, &payload) != nil || payload == nil) {
			fail(w, 400, errors.New("无效任务请求"))
			return true
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
	}
	if path == "/requirements" && r.Method == "POST" {
		// Read-only draft preview. Never grant permissions, persist the
		// draft, wake the scheduler or forward it to Studio.
		var required bool
		err := s.db.QueryRowContext(r.Context(), "SELECT "+taskStudioContext+
			" FROM (SELECT ? AS project_id, ? AS thread_id) scheduled_tasks",
			str(payload, "projectId"), str(payload, "threadId")).Scan(&required)
		if err != nil {
			fail(w, 500, err)
			return true
		}
		payload["studioContext"] = required
		respond(w, 200, s.taskRequirements(s.db, payload))
		return true
	}
	if e := s.scheduler.ready(); e != nil {
		fail(w, 500, e)
		return true
	}
	// Studio alone authorizes Full access and computer control.
	if payload["access"] == "full" || slices.Contains(list(payload["tools"]), any("computer")) {
		if c != nil {
			return false
		}
		fail(w, 403, errors.New("完全访问和操作电脑需先启动 Studio 验证权限"))
		return true
	}
	tx, e := s.db.Begin()
	if e != nil {
		fail(w, 500, e)
		return true
	}
	defer tx.Rollback()
	if c != nil && r.Method == "DELETE" {
		// Let Studio also cancel any active tool or provider operation it owns.
		var delegated bool
		if e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE task_id=? AND status='running' AND worker_id NOT LIKE 'bq-go-%')", strings.TrimPrefix(path, "/")).Scan(&delegated); e != nil {
			fail(w, 500, e)
			return true
		}
		if delegated {
			return false
		}
	}
	code, result, e := s.taskRequest(tx, r, path, payload)
	if e != nil {
		if code < 400 {
			code = 500
		}
		fail(w, code, e)
		return true
	}
	if e = tx.Commit(); e != nil {
		fail(w, 500, e)
		return true
	}
	if r.Method != "GET" {
		s.scheduler.signal()
	}
	if path == "" && r.Method == "GET" {
		// Only the running Studio can report its installation's computer
		// policy. Do not hold the SQLite transaction during this lookup.
		list := result.(M)
		list["computerUseUnavailable"], list["computerUseUnavailableCode"] = "请先启动 Studio 验证操作电脑权限", "off"
		if c != nil {
			ctx, cancel := context.WithTimeout(r.Context(), time.Second)
			defer cancel()
			var policy M
			if err := c.Get(ctx, "/api/scheduled-tasks", &policy); err == nil {
				list["computerUseUnavailable"], list["computerUseUnavailableCode"] = policy["computerUseUnavailable"], policy["computerUseUnavailableCode"]
			} else {
				list["computerUseUnavailable"], list["computerUseUnavailableCode"] = "暂时无法验证操作电脑权限", "other"
			}
		}
	}
	if code == 204 {
		w.WriteHeader(code)
	} else {
		respond(w, code, result)
	}
	return true
}
func (s *Service) taskRequest(tx *sql.Tx, r *http.Request, path string, payload M) (int, any, error) {
	method := r.Method
	if path == "/runs" && method == "GET" {
		a, e := taskActivity(tx, r.URL.Query().Get("since"))
		if e != nil {
			return 400, nil, e
		}
		return 200, a, nil
	}
	if path == "" && method == "GET" {
		tasks, e := taskRows(tx, "ORDER BY created_at DESC,rowid DESC")
		if e != nil {
			return 500, nil, e
		}
		for _, t := range tasks {
			if e = s.taskSummary(tx, t); e != nil {
				return 500, nil, e
			}
		}
		return 200, M{"tasks": tasks, "now": now(), "native": true}, nil
	}
	id, run := strings.CutSuffix(strings.TrimPrefix(path, "/"), "/run")
	create := path == "" && method == "POST"
	t := M{}
	if create {
		var count int
		if e := tx.QueryRow("SELECT COUNT(*) FROM scheduled_tasks").Scan(&count); e != nil {
			return 500, nil, e
		}
		if count >= 100 {
			return 409, nil, errors.New("最多可以保存 100 项任务")
		}
		id = randomID()
		t["id"] = id
		for _, f := range taskFields {
			t[f.key] = f.initial
		}
	} else {
		items, e := taskRows(tx, "WHERE id=?", id)
		if e != nil {
			return 500, nil, e
		}
		if len(items) == 0 {
			return 404, nil, errors.New("任务不存在")
		}
		t = items[0]
	}
	switch {
	case run && method == "POST":
		if len(payload) > 1 || len(payload) == 1 && payload["loadModel"] == nil {
			return 422, nil, errors.New("无效的运行参数")
		}
		if v, ok := payload["loadModel"]; ok {
			if _, ok := v.(bool); !ok {
				return 422, nil, errors.New("无效的模型加载选项")
			}
		}
		var exists bool
		if e := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM scheduled_task_runs WHERE task_id=? AND "+activeRun+")", id).Scan(&exists); e != nil {
			return 500, nil, e
		}
		if exists {
			return 409, nil, errors.New("该任务已排队或正在执行")
		}
		runID := randomID()
		_, e := tx.Exec("INSERT INTO scheduled_task_runs(id,task_id,source,status,created_at,allow_model_load) VALUES(?,?,'manual','queued',?,?)", runID, id, now(), payload["loadModel"] == true)
		if e != nil {
			return 500, nil, e
		}
		v, e := one(tx, taskRuns+runTable+"WHERE id=?", runID)
		return 202, v, e
	case run:
		return 405, nil, errors.New("需要 POST")
	case method == "DELETE":
		_, e := tx.Exec("DELETE FROM scheduled_tasks WHERE id=?", id)
		return 204, nil, e
	case create || method == "PATCH":
		if e := saveTask(tx, t, payload, create); e != nil {
			return 422, nil, e
		}
		items, e := taskRows(tx, "WHERE id=?", id)
		if e != nil {
			return 500, nil, e
		}
		t = items[0]
	case method != "GET":
		return 405, nil, errors.New("不支持的任务操作")
	}
	e := s.taskSummary(tx, t)
	if create {
		return 201, t, e
	}
	return 200, t, e
}
