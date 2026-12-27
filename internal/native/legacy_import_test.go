package native

import (
	"os"
	"strings"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestLegacyOwnerContent(t *testing.T) {
	root := t.TempDir()
	db, e := openDB(join(root, "studio", "studio.db"))
	if e != nil {
		t.Fatal(e)
	}
	_, e = db.Exec(schema + `;
    CREATE TABLE training_runs(id TEXT PRIMARY KEY,status TEXT,started_at TEXT,model_name TEXT,dataset_name TEXT,config_json TEXT,output_dir TEXT,final_step INTEGER,loss_sparkline TEXT);
    INSERT INTO training_runs VALUES ('old','completed','2026-01-01T10:15:20Z','local/model','local/data','{"project_name":"demo","hf_token":"private-token","use_lora":true,"s3_config":{"access_key_id":"private-key"}}',NULL,4,'[1.1,0.5]');
    INSERT INTO training_runs VALUES ('interrupted','running','2026-01-01T10:15:21Z','b','a','broken',NULL,1,NULL);
    CREATE TABLE training_metrics(run_id TEXT,step INTEGER,loss REAL,learning_rate REAL,rl_json TEXT);
    INSERT INTO training_metrics VALUES ('old',1,1.1,0.01,NULL),('old',4,0.5,0.005,'{"reward":0.25}'),('missing',1,2,0.1,NULL);
    CREATE TABLE prompt_entries(id TEXT,name TEXT,text TEXT,created_at INTEGER,updated_at INTEGER);
    INSERT INTO prompt_entries VALUES ('demo','demo','prompt',1,2);
    CREATE TABLE prompt_lists(id TEXT,name TEXT,items_json TEXT,created_at INTEGER,updated_at INTEGER);
    INSERT INTO prompt_lists VALUES('example','list','["a","b"]',1,2);
    CREATE TABLE characters(id TEXT,name TEXT,system_prompt TEXT,favorite INTEGER);
    INSERT INTO characters VALUES('actor','actor','act',1);
    CREATE TABLE personas(id TEXT,name TEXT,is_default INTEGER);
    INSERT INTO personas VALUES('identity','identity',1);
    CREATE TABLE chat_scene(thread_id TEXT,settings_json TEXT,persona_id TEXT);
    INSERT INTO chat_scene VALUES('role-chat','{"style":"stage"}','identity');
    CREATE TABLE chat_cast(thread_id TEXT,character_id TEXT,position INTEGER,muted INTEGER);
    INSERT INTO chat_cast VALUES('role-chat','actor',0,1);`)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("INSERT INTO chat_threads(id,title,model_type,created_at) VALUES('role-chat','existing','base',1)"); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("UPDATE training_runs SET output_dir=? WHERE id='old'", root); e != nil {
		t.Fatal(e)
	}
	db.Close()
	open := func() *Service {
		s, e := New(t.Context(), root, hostenv.Config{}, func(msg string) { t.Log(msg) })
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	s := open()
	defer s.Close()
	detail := agentAPI(t, s, "GET", "train/runs/old", nil, 200)
	run, metrics := obj(detail["run"]), obj(detail["metrics"])
	if run["legacy"] != true || run["can_resume"] != false || run["project_name"] != "demo" ||
		strings.Contains(encode(detail), "private-") ||
		encode(metrics["steps"]) != "[1,4]" ||
		len(list(metrics["rl"])) != 1 {
		t.Fatal(detail)
	}
	if obj(agentAPI(t, s, "GET", "train/runs/interrupted", nil, 200)["run"])["status"] != "failed" {
		t.Fatal("orphaned task")
	}
	if v := agentAPI(t, s, "GET", "characters/actor", nil, 200); v["systemPrompt"] != "act" || v["favorite"] != true {
		t.Fatal(v)
	}
	if v := agentAPI(t, s, "GET", "characters/chats/role-chat", nil, 200); v["personaId"] != "identity" ||
		obj(list(v["cast"])[0])["muted"] != true {
		t.Fatal(v)
	}
	if v := agentAPI(t, s, "GET", "prompts/lists", nil, 200); len(list(obj(list(v["lists"])[0])["items"])) != 2 {
		t.Fatal(v)
	}
	if v := agentAPI(t, s, "GET", "prompts/entries", nil, 200); len(list(v["entries"])) != 1 {
		t.Fatal(v)
	}
	agentAPI(t, s, "DELETE", "train/runs/old?delete_artifacts=true", nil, 400)
	agentAPI(t, s, "DELETE", "train/runs/old", nil, 200)
	agentAPI(t, s, "DELETE", "prompts/entries/demo", nil, 200)
	s.Close()
	fresh := open()
	defer fresh.Close()
	if n := num(agentAPI(t, fresh, "GET", "train/runs", nil, 200), "total"); n != 1 {
		t.Fatal("deleted record returned", n)
	}
	if n := len(list(agentAPI(t, fresh, "GET", "prompts/entries", nil, 200)["entries"])); n != 0 {
		t.Fatal("deleted prompt returned")
	}
	if _, e := os.Stat(join(root, "workspace")); !os.IsNotExist(e) {
		t.Fatal("switched to new workspace")
	}
}

func TestFreshOwnerWorkspace(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(join(root, "studio"), 0700); err != nil {
		t.Fatal(err)
	}
	s, e := New(t.Context(), root, hostenv.Config{}, func(string) {})
	if e != nil {
		t.Fatal(e)
	}
	s.Close()
	if _, e = os.Stat(join(root, "workspace", "bqtrain.db")); e != nil {
		t.Fatal(e)
	}
	if entries, e := os.ReadDir(join(root, "studio")); e != nil || len(entries) > 0 {
		t.Fatal("populated unrelated directory", entries, e)
	}
}
