package native

import (
	"database/sql"
	"errors"
	"strconv"
)

// Capture the terminal transition in the same transaction as the run.
// Renames, restoring old runs and manual stops do not notify. Sequence
// numbers keep simultaneous completions and reconnects unambiguous.
const trainingActivitySQL = `
CREATE TABLE IF NOT EXISTS bq_training_activity(
 seq INTEGER PRIMARY KEY AUTOINCREMENT,
 run_id TEXT NOT NULL UNIQUE REFERENCES bq_train_runs(id) ON DELETE CASCADE,
 media INTEGER NOT NULL, status TEXT NOT NULL, finished_at INTEGER NOT NULL);
CREATE TRIGGER IF NOT EXISTS bq_training_finished AFTER UPDATE OF record ON bq_train_runs
 WHEN json_extract(OLD.record,'$.status')='running'
  AND json_extract(NEW.record,'$.status') IN ('completed','failed')
 BEGIN
 INSERT OR IGNORE INTO bq_training_activity(run_id,media,status,finished_at)
 VALUES (NEW.id,NEW.media,json_extract(NEW.record,'$.status'),CAST(COALESCE(json_extract(NEW.record,'$.ended_at'),unixepoch())*1000 AS INTEGER));
 END;
`

func appendTrainingActivity(tx *sql.Tx, activity M, after string) error {
	var latest int64
	if e := tx.QueryRow("SELECT coalesce(max(seq),0) FROM sqlite_sequence WHERE name='bq_training_activity'").Scan(&latest); e != nil {
		return e
	}
	activity["trainingCursor"] = latest
	activity["training"] = []M{}
	if after == "latest" {
		return nil
	}
	n, e := strconv.ParseInt(after, 10, 64)
	if e != nil || n < 0 {
		return errors.New("无效的训练通知游标")
	}
	if n >= latest {
		return nil
	}
	updates, e := rows(tx, `SELECT seq,run_id job,media,status,finished_at finishedAt
 FROM bq_training_activity WHERE seq>? ORDER BY seq LIMIT 41`, n)
	if e != nil {
		return e
	}
	if len(updates) > 40 {
		updates = updates[:40]
		activity["trainingCursor"] = updates[len(updates)-1]["seq"]
		activity["moreTraining"] = true
	}
	activity["training"] = updates
	return nil
}
