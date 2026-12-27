package native

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Older desktop builds kept these records in the owner's SQLite file. Copy
// only user data, never login sessions, running processes or execution grants.
// One transaction and a marker prevent deleted records from returning on restart.
func (s *Service) importLegacy() error {
	if s.dataDir != "studio" {
		return nil
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec("CREATE TABLE IF NOT EXISTS bq_migrations(name TEXT PRIMARY KEY)"); e != nil {
		return e
	}
	marker, e := tx.Exec("INSERT OR IGNORE INTO bq_migrations VALUES('owner-content-v1')")
	if e != nil {
		return e
	}
	if n, _ := marker.RowsAffected(); n == 0 {
		return nil
	}

	if e = legacyTable(tx, "training_runs", func(row M) error {
		id := str(row, "id")
		if !jobKey.MatchString(id) {
			return nil
		}
		cfg := safeTrainingConfig(obj(row["config"]))
		run := M{"id": id, "job_id": id, "legacy": true, "diffusion": false, "can_resume": false,
			"resume_blocked_reason": "旧记录可复用参数和导出权重，恢复需要本机生成的完整检查点", "project_name": cfg["project_name"]}
		for _, k := range strings.Fields("model_name dataset_name status started_at ended_at total_steps final_step final_loss display_name error_message duration_seconds output_dir resumed_from_run_id gpu_peak_allocated_bytes gpu_peak_reserved_bytes host_peak_rss_bytes host_peak_commit_bytes") {
			if row[k] != nil {
				run[k] = row[k]
			}
		}
		if row["status"] == "running" {
			run["status"] = "failed"
			run["error_message"] = "旧任务已中断"
		}
		dir := str(row, "output_dir")
		run["artifacts_available"] = filepath.IsAbs(dir)
		if !filepath.IsAbs(dir) {
			delete(run, "output_dir")
		}
		var spark []float64
		if json.Unmarshal([]byte(str(row, "loss_sparkline")), &spark) == nil {
			run["loss_sparkline"] = spark
		}
		started := int64(num(row, "started_at"))
		for _, layout := range []string{time.RFC3339Nano, time.DateTime, "2006-01-02T15:04:05"} {
			if value, err := time.Parse(layout, str(row, "started_at")); err == nil {
				started = value.Unix()
				break
			}
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO bq_train_runs(id,media,started,record,config,acknowledged) VALUES(?,0,?,?,?,1)", id, started, encode(run), encode(cfg))
		return err
	}); e != nil {
		return e
	}
	if e = legacyTable(tx, "training_metrics", func(row M) error {
		id := str(row, "run_id")
		if !jobKey.MatchString(id) || num(row, "step") < 0 {
			return nil
		}
		point := M{}
		for _, k := range strings.Fields("step loss learning_rate grad_norm eval_loss epoch num_tokens elapsed_seconds") {
			if row[k] != nil {
				point[k] = row[k]
			}
		}
		if metrics := obj(row["rl"]); len(metrics) > 0 {
			point["rl_metrics"] = metrics
		}
		_, err := tx.Exec(`INSERT OR IGNORE INTO bq_train_metrics(id,step,point)
           SELECT id,?,? FROM bq_train_runs WHERE id=? AND json_extract(record,'$.legacy')=1`, row["step"], encode(point), id)
		return err
	}); e != nil {
		return e
	}
	for table, kind := range map[string]string{"prompt_entries": "entries", "prompt_lists": "lists", "characters": "characters", "personas": "personas"} {
		if e = legacyTable(tx, table, func(row M) error {
			id := str(row, "id")
			if !workspaceBaseName(id) || str(row, "name") == "" {
				return nil
			}
			item := M{}
			for _, field := range strings.Fields("id name text items description personality scenario first_mes alternate_greetings mes_example system_prompt post_history_instructions creator_notes creator character_version tags talkativeness depth_prompt character_book extensions card avatar_type avatar_rev created_at updated_at last_chat_at") {
				if row[field] == nil {
					continue
				}
				words := strings.Split(field, "_")
				for i := 1; i < len(words); i++ {
					words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
				}
				item[strings.Join(words, "")] = row[field]
			}
			var avatar []byte
			if kind == "characters" || kind == "personas" {
				item["favorite"] = num(row, "favorite") == 1
				item["isDefault"] = num(row, "is_default") == 1
				if str(row, "avatar_type") != "" {
					avatar = s.legacyAvatar(kind, id)
				}
				item["hasAvatar"] = len(avatar) > 0
			}
			_, err := tx.Exec("INSERT OR IGNORE INTO bq_items(kind,id,item,avatar,updated) VALUES(?,?,?,?,?)", kind, id, encode(item), avatar, num(row, "updated_at"))
			return err
		}); e != nil {
			return e
		}
	}
	casts := map[string][]M{}
	if e = legacyTable(tx, "chat_cast", func(row M) error {
		id := str(row, "thread_id")
		casts[id] = append(casts[id], M{"characterId": row["character_id"], "muted": num(row, "muted") == 1, "position": num(row, "position")})
		return nil
	}); e != nil {
		return e
	}
	if e = legacyTable(tx, "chat_scene", func(row M) error {
		id := str(row, "thread_id")
		cast := casts[id]
		if cast == nil {
			cast = []M{}
		}
		slices.SortStableFunc(cast, func(a, b M) int { return cmp.Compare(num(a, "position"), num(b, "position")) })
		scene := M{"threadId": id, "cast": cast, "settings": obj(row["settings"]), "personaId": row["persona_id"]}
		_, err := tx.Exec("INSERT OR IGNORE INTO bq_scenes(thread,scene) SELECT id,? FROM chat_threads WHERE id=?", encode(scene), id)
		return err
	}); e != nil {
		return e
	}
	return tx.Commit()
}

func (s *Service) legacyAvatar(kind, id string) []byte {
	dir, e := s.openDataFolder(join(s.dataDir, kind), false)
	if e != nil {
		return nil
	}
	defer dir.Close()
	f, e := openWorkspaceFile(dir, id+".img")
	if e != nil {
		return nil
	}
	defer f.Close()
	data, e := mediaRead(f, 8<<20)
	if e != nil {
		return nil
	}
	if _, e = decodeMediaImage(data); e != nil {
		return nil
	}
	return data
}

// Read one row at a time, tolerating optional columns added over the years.
// Table names are a fixed list in importLegacy, never request parameters.
func legacyTable(tx *sql.Tx, table string, visit func(M) error) error {
	var found int
	if e := tx.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&found); e != nil ||
		found == 0 {
		return e
	}
	rs, e := tx.Query("SELECT * FROM " + table)
	if e != nil {
		return e
	}
	defer rs.Close()
	cols, e := rs.Columns()
	if e != nil {
		return e
	}
	values := make([]any, len(cols))
	pointers := make([]any, len(cols))
	for i := range values {
		pointers[i] = &values[i]
	}
	for rs.Next() {
		if e = rs.Scan(pointers...); e != nil {
			return e
		}
		row := M{}
		for i, k := range cols {
			v := values[i]
			if field, ok := strings.CutSuffix(k, "_json"); ok {
				raw, _ := v.(string)
				k = field
				if json.Unmarshal([]byte(raw), &v) != nil {
					continue
				}
			}
			row[k] = v
		}
		if e = visit(row); e != nil {
			return e
		}
	}
	return rs.Err()
}
