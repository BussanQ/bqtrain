package native

import (
	"encoding/base64"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestVoiceSettings(t *testing.T) {
	s := testService(t)
	const base = audioAPI + "dictation"
	format := M{
		"action": "format",
		"text":   "BQ train and training, go! 训练包子。",
		"save":   true,
		"engine": "local",
		"thread": "room",
	}
	if out := mediaResponse(t, s, "POST", base, format); out["id"] != nil {
		t.Fatal("stored by default")
	}
	if _, e := s.db.Exec("INSERT INTO chat_threads(id,title,model_type,model_id,created_at) VALUES('room','Voice sample','base','test',1)"); e != nil {
		t.Fatal(e)
	}
	set := M{
		"remember": true,
		"rate":     1.3,
		"engine":   "system",
		"dictionary": []M{
			{"written": "Go"},
			{"heard": "训练包", "written": "bqtrain"},
			{"heard": "bq train", "written": "BQTrain"},
			{"heard": "train", "written": "Train"},
		},
	}
	mediaResponse(t, s, "PUT", audioAPI+"preferences", set)
	mediaCall(t, s, "PUT", audioAPI+"preferences", M{"volume": 3}, 400)
	mediaCall(
		t,
		s,
		"PUT",
		audioAPI+"preferences",
		M{"dictionary": []M{{"heard": "a", "written": "b"}, {"heard": "A", "written": "c"}}},
		400,
	)
	format["temporary"] = true
	if out := mediaResponse(t, s, "POST", base, format); out["id"] != nil ||
		out["text"] != "BQTrain and training, Go! bqtrain子。" {
		t.Fatal(out)
	}
	format["temporary"] = false
	saved := mediaResponse(t, s, "POST", base, format)
	rows := list(mediaResponse(t, s, "GET", base+"?order=alpha&q=training", nil)["items"])
	if len(rows) != 1 || obj(rows[0])["thread"] != "room" || !strings.Contains(str(obj(rows[0]), "text"), "Go!") {
		t.Fatal(rows)
	}
	del := M{"id": saved["id"], "action": "delete", "confirmed": true, "delete_thread": true, "thread": "different"}
	mediaCall(t, s, "POST", base, del, 400)
	if len(list(mediaResponse(t, s, "GET", base, nil)["items"])) != 1 {
		t.Fatal("partial delete")
	}
	del["thread"] = "room"
	mediaResponse(t, s, "POST", base, del)
	if len(list(mediaResponse(t, s, "GET", base, nil)["items"])) != 0 {
		t.Fatal("not deleted")
	}
	var n int
	if e := s.db.QueryRow("SELECT count(*) FROM chat_threads WHERE id='room'").Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
}

func TestVoiceSettingsProvider(t *testing.T) {
	s := testService(t)
	var sent atomic.Int32
	id := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		if r.URL.Path != "/v1/audio/transcriptions" || r.FormValue("language") != "en" ||
			r.FormValue("model") != "speech" {
			t.Errorf("invalid provider request %s", r.URL.Path)
		}
		w.Write([]byte(`{"text":"Hello there","language":"en"}`))
	})
	sources, e := s.mediaProviders()
	if e != nil || len(sources) != 1 || str(sources[0], "updated_at") == "" {
		t.Fatal(e, sources)
	}
	data := M{
		"version":     sources[0]["updated_at"],
		"provider_id": id,
		"language":    "en",
		"model":       "speech",
		"audio":       base64.StdEncoding.EncodeToString(waveFixture()),
	}
	const route = audioAPI + "dictate"
	mediaCall(t, s, "POST", route, data, 400)
	data["share"] = true
	data["version"] = "stale"
	mediaCall(t, s, "POST", route, data, 400)
	mediaCall(
		t,
		s,
		"POST",
		audioAPI+"speech",
		M{"version": "stale", "model": "speech", "provider_id": id, "input": "private text"},
		400,
	)
	if sent.Load() != 0 {
		t.Error("sent without matching consent")
	}
	data["version"] = sources[0]["updated_at"]
	if result := mediaResponse(t, s, "POST", route, data); result["text"] != "Hello there" || sent.Load() != 1 {
		t.Fatal(result)
	}
	if len(list(mediaResponse(t, s, "GET", audioAPI+"transcripts", nil)["transcripts"])) != 0 {
		t.Error("saved raw recognition")
	}
	if len(list(mediaResponse(t, s, "GET", audioAPI+"dictation", nil)["items"])) != 0 {
		t.Error("saved private dictation")
	}
}
