package native

import (
	"fmt"
	"strings"
	"testing"
)

func TestTrainingNotices(t *testing.T) {
	s := testService(t)
	s.StartScheduler(func() bool { return true })
	const endpoint = "/runs?training_cursor="
	if v := taskAPI(t, s, "GET", endpoint+"latest", nil, 200); num(v, "trainingCursor") != 0 ||
		len(list(v["training"])) != 0 {
		t.Fatal(v)
	}
	taskAPI(t, s, "GET", endpoint+"-1", nil, 400)
	for i := 0; i < 43; i++ {
		id := fmt.Sprintf("event-%d", i)
		if _, e := s.db.Exec(`INSERT INTO bq_train_runs(id,media,started,record,config) VALUES(?,?,1,'{"status":"running"}','{}')`, id, i%2); e != nil {
			t.Fatal(e)
		}
		status := "completed"
		if i == 0 {
			status = "stopped"
		} else if i%2 == 1 {
			status = "failed"
		}
		if _, e := s.db.Exec("UPDATE bq_train_runs SET record=? WHERE id=?", encode(M{"status": status, "ended_at": 2, "model_name": "private model", "error_message": "private path"}), id); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.db.Exec(`UPDATE bq_train_runs SET record=json_set(record,'$.display_name','changed')`); e != nil {
		t.Fatal(e)
	}
	recent := taskAPI(t, s, "GET", endpoint+"latest", nil, 200)
	if num(recent, "trainingCursor") != 42 || len(list(recent["training"])) != 0 {
		t.Fatal(recent)
	}
	page := taskAPI(t, s, "GET", endpoint+"0", nil, 200)
	items := list(page["training"])
	if num(page, "trainingCursor") != 40 || page["moreTraining"] != true || len(items) != 40 ||
		obj(items[0])["status"] != "failed" ||
		obj(items[0])["job"] != "event-1" ||
		strings.Contains(encode(items), "private") {
		t.Fatal("first page", len(items), page["trainingCursor"])
	}
	page = taskAPI(t, s, "GET", endpoint+"40", nil, 200)
	if len(list(page["training"])) != 2 || num(page, "trainingCursor") != 42 {
		t.Fatal(page)
	}
	page = taskAPI(t, s, "GET", endpoint+"42", nil, 200)
	if len(list(page["training"])) != 0 {
		t.Fatal("duplicated training event")
	}
}
