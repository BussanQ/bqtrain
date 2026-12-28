package transfer

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func store(t *testing.T, root, name, stringData string) {
	t.Helper()
	file := filepath.Join(root, name)
	if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
		t.Fatal(e)
	}
	data := []byte(stringData)
	if strings.HasSuffix(name, ".zst") || strings.HasSuffix(name, ".zstd") {
		w, e := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
		if e != nil {
			t.Fatal(e)
		}
		data = w.EncodeAll(data, nil)
		w.Close()
	}
	if e := os.WriteFile(file, data, 0600); e != nil {
		t.Fatal(e)
	}
}
func verify(t *testing.T, key, dir string) {
	t.Helper()
	p, e := Scan(t.Context(), key, dir, nil)
	if e != nil || len(p.Threads) != 1 {
		t.Fatalf("%s %v %v", key, p, e)
	}
	row := p.Threads[0]
	if row.Count < 2 || len(row.Messages) != 0 {
		t.Fatalf("%s %v", key, row)
	}
	data, _ := json.Marshal(p)
	if strings.Contains(string(data), "hidden-answer") || strings.Contains(string(data), "sensitive-system") {
		t.Fatalf("%s preview exposed content", key)
	}
	got, e := Scan(t.Context(), key, dir, func(id, group string) bool { return id == row.ID })
	if e != nil || p.Revision != got.Revision {
		t.Fatal("unstable preview", key, e)
	}
	msgs := got.Threads[0].Messages
	txt, _ := json.Marshal(msgs)
	if len(msgs) != row.Count || msgs[0].Role != "user" || msgs[len(msgs)-1].Role != "assistant" ||
		msgs[1].Parent != msgs[0].ID ||
		!strings.Contains(string(txt), "hidden-answer") ||
		strings.Contains(string(txt), "sensitive-system") {
		t.Fatalf("%s %s", key, txt)
	}
}
func TestLocalTextSources(t *testing.T) {
	for _, entry := range []struct{ key, path, body string }{
		{"claude", "projects/repo/s.jsonl", `{"type":"user","uuid":"u","cwd":"/tmp/repo","message":{"role":"user","content":"hello"}}
{"type":"assistant","uuid":"a","parentUuid":"u","message":{"role":"assistant","content":[{"type":"text","text":"hidden-answer"}]}}
{"type":"user","isMeta":true,"message":{"content":"sensitive-system"}}`},
		{"codex", "sessions/2026/11/07/rollout-demo.jsonl.zst", `{"type":"session_meta","payload":{"id":"id","cwd":"/tmp/repo"}}
{"type":"response_item","payload":{"type":"message","role":"developer","content":"sensitive-system"}}
{"type":"event_msg","payload":{"type":"user_message","message":"duplicate"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hidden-answer"}]}}`},
		{"cursor", "projects/a/agent-transcripts/demo/demo.jsonl", `{"role":"user","message":{"content":[{"type":"text","text":"sensitive-system<user_query>hello</user_query>"}]}}
{"role":"assistant","message":{"content":"hidden-answer"}}`},
		{"dsh", "sessions/test/session.v1.jsonl.zstd", `{"kind":"user/message","data":{"content":"hello"}}
{"kind":"assistant/message","data":{"content":"hidden-answer"}}`},
		{"gemini", "tmp/abc/chats/session-test.json", `{"summary":"demo","messages":[{"type":"user","content":"hello"},{"type":"gemini","content":"hidden-answer"}]}`},
		{"pi", "sessions/demo/run.jsonl", `{"type":"session","cwd":"/tmp/demo"}
{"type":"message","id":"u","message":{"role":"user","content":"hello"}}
{"type":"message","id":"a","message":{"role":"assistant","content":"hidden-answer"}}`},
		{"jan", "threads/session/messages.jsonl", `{"role":"user","content":[{"type":"text","text":"hello"}]}
{"role":"assistant","content":[{"type":"text","text":"hidden-answer"}]}`},
		{"lmstudio", "conversations/abc.conversation.json", `{"name":"demo","messages":[{"versions":[{"role":"user","content":[{"type":"text","text":"hello"}]}]},{"versions":[{"role":"assistant","content":[{"type":"text","text":"hidden-answer"}]}]}]}`},
	} {
		t.Run(entry.key, func(t *testing.T) {
			dir := t.TempDir()
			store(t, dir, entry.path, entry.body)
			verify(t, entry.key, dir)
		})
	}
}
func TestLocalSQLiteSources(t *testing.T) {
	for _, test := range []struct{ key, file, schema string }{
		{"ollama", "db.sqlite", `CREATE TABLE chats(id INTEGER,title TEXT);INSERT INTO chats VALUES(1,'hello');
 CREATE TABLE messages(id INTEGER,chat_id INTEGER,role TEXT,content TEXT,created_at INTEGER);
 INSERT INTO messages VALUES(2,1,'assistant','hidden-answer',200),(1,1,'user','hello',100);`},
		{"hermes", "profiles/test/state.db", `CREATE TABLE sessions(id TEXT,cwd TEXT);INSERT INTO sessions VALUES('abc','/tmp/hello');
 CREATE TABLE messages(id INTEGER,session_id TEXT,role TEXT,content TEXT,timestamp REAL);
 INSERT INTO messages VALUES(1,'abc','user','hello',100),(2,'abc','assistant','hidden-answer',200);`},
		{"opencode", "opencode.db", `CREATE TABLE session(id TEXT,title TEXT,directory TEXT);INSERT INTO session VALUES('s','test','/tmp/test');
 CREATE TABLE message(id TEXT,session_id TEXT,time_created INTEGER,data TEXT);
 INSERT INTO message VALUES('m1','s',10,'{"role":"user"}'),('m2','s',20,'{"role":"assistant"}');
 CREATE TABLE part(id TEXT,session_id TEXT,message_id TEXT,data TEXT);
 INSERT INTO part VALUES('p1','s','m1','{"type":"text","text":"hello"}'),('p2','s','m2','{"type":"text","text":"hidden-answer"}');`},
		{"opencode", "opencode-test.db", `CREATE TABLE session_v2(id TEXT,title TEXT);INSERT INTO session_v2 VALUES('s','test');
 CREATE TABLE session_message(id TEXT,session_id TEXT,seq INTEGER,type TEXT);
 INSERT INTO session_message VALUES('m1','s',1,'user'),('m2','s',2,'assistant');
 CREATE TABLE session_part(id TEXT,message_id TEXT,type TEXT,data TEXT);
 INSERT INTO session_part VALUES('p1','m1','text','{"text":"hello"}'),('p2','m2','text','{"text":"hidden-answer"}');`},
		{"bqtrain", "workspace/bqtrain.db", `CREATE TABLE bq_train_runs(id TEXT);CREATE TABLE bq_project_roots(project_id TEXT);CREATE TABLE chat_projects(id TEXT,name TEXT,instructions TEXT);INSERT INTO chat_projects VALUES('demo','example','none');
 CREATE TABLE chat_threads(id TEXT,project_id TEXT);INSERT INTO chat_threads VALUES('a','demo');
 CREATE TABLE chat_messages(id TEXT,thread_id TEXT,role TEXT,content_json TEXT,created_at INTEGER);
 INSERT INTO chat_messages VALUES('a1','a','user','[{"type":"text","text":"hello"}]',1),('a2','a','assistant','[{"type":"text","text":"hidden-answer"}]',2);
 CREATE TABLE credential_secrets(key TEXT);INSERT INTO credential_secrets VALUES('sensitive-system');`},
	} {
		t.Run(test.key, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, test.file)
			if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
				t.Fatal(e)
			}
			db, e := sql.Open("sqlite3", file)
			if e != nil {
				t.Fatal(e)
			}
			defer db.Close()
			if _, e = db.Exec("PRAGMA journal_mode=WAL;" + test.schema); e != nil {
				t.Fatal(e)
			}
			wal, e := os.Stat(file + "-wal")
			if e != nil || wal.Size() == 0 {
				t.Fatal("expected active WAL")
			}
			verify(t, test.key, dir)
			after, e := os.Stat(file + "-wal")
			if e != nil || after.ModTime() != wal.ModTime() || after.Size() != wal.Size() {
				t.Fatal("changed source WAL")
			}
		})
	}
}
func TestInertImports(t *testing.T) {
	dir := t.TempDir()
	store(t, dir, "projects/one/run.jsonl", `{"type":"user","uuid":"u","message":{"role":"user","content":"hello"}}
{"type":"assistant","uuid":"a","message":{"role":"assistant","content":[{"type":"tool_use","id":"r","toolApprovalId":"x","name":"read","input":{"a":1},"pending":true}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"r","content":"test-output"}]}}
{"type":"assistant","uuid":"b","parentUuid":"u","message":{"role":"assistant","content":"branch"}}`)
	store(t, dir, "CLAUDE.md", "fixture instruction")
	_ = os.Symlink(filepath.Join(dir, "projects", "one", "run.jsonl"), filepath.Join(dir, "projects", "link.jsonl"))
	idx, e := Scan(t.Context(), "claude", dir, func(string, string) bool { return true })
	if e != nil || len(idx.Threads) != 1 || idx.Instructions != "fixture instruction" {
		t.Fatal(idx, e)
	}
	m := idx.Threads[0].Messages
	if len(m) != 3 || m[2].Parent != "u" || m[1].Parts[0]["result"] != "test-output" ||
		m[1].Parts[0]["pending"] != false ||
		m[1].Parts[0]["toolApprovalId"] != nil {
		t.Fatal(m)
	}
}

func TestBackupRequiresBQTrainSchema(t *testing.T) {
	dir := t.TempDir()
	db, err := sql.Open("sqlite3", filepath.Join(dir, "bqtrain.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`CREATE TABLE chat_threads(id TEXT,project_id TEXT);
   INSERT INTO chat_threads VALUES('a','demo');
   CREATE TABLE chat_messages(id TEXT,thread_id TEXT,role TEXT,content_json TEXT);
   INSERT INTO chat_messages VALUES('m','a','user','"secret"')`); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	idx, err := Review(t.Context(), "bqtrain", dir, Selection{})
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Threads) != 0 || len(idx.Projects) != 0 || len(idx.Warnings) != 1 {
		t.Fatal("unrecognized database accepted", idx)
	}
}

func TestBackupNeedsSelection(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	source, e := Lookup("bqtrain")
	if e != nil || len(source.Locations(home)) != 0 {
		t.Fatal("unexpected backup discovery", e)
	}
	if _, err := Review(t.Context(), "bqtrain", "", Selection{}); err == nil || !strings.Contains(err.Error(), "备份目录") {
		t.Fatal(err)
	}
}
