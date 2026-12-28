package native

import (
	"archive/zip"
	"bytes"
	"io"
	"testing"
)

func TestAudioGroupLifecycle(t *testing.T) {
	s := testService(t)
	raw := waveFixture()
	item := mediaResponse(t, s, "POST", audioAPI+"inputs?name=source.wav", raw)
	record := audioAPI + "inputs/" + str(item, "id")
	w, _ := readMediaWave(raw)
	track := audioTrack{"vocals", w}
	cfg := M{"model": "fixture", "workflow": "separate", "inputs": M{"source": M{"input_id": item["id"]}}}
	v, e := s.saveAudioTracks(t.Context(), cfg, []audioTrack{track, {"other", w}})
	if e != nil {
		t.Fatal(e)
	}
	group := audioAPI + "gallery/group/" + str(v, "group_id")
	clips := list(mediaResponse(t, s, "GET", group, nil)["clips"])
	if len(clips) != 2 || obj(clips[0])["role"] != "vocals" {
		t.Fatal(clips)
	}
	id := str(obj(clips[0]), "id")
	base := audioAPI + "gallery/" + id
	mediaResponse(t, s, "PATCH", base, M{"archived": true, "pinned": true})
	if !bytes.Equal(mediaCall(t, s, "GET", base+"/source/file", nil, 200).Body.Bytes(), raw) {
		t.Fatal("invalid source")
	}
	data := mediaCall(t, s, "GET", group+"/file", nil, 200).Body.Bytes()
	z, e := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if e != nil || len(z.File) != 2 {
		t.Fatal(e)
	}
	for i, f := range z.File {
		reader, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		body, e := io.ReadAll(reader)
		reader.Close()
		if e != nil || !bytes.Equal(body, raw) || i == 0 && f.Name != "01-vocals.wav" {
			t.Fatal(e, f.Name)
		}
	}
	mediaCall(t, s, "DELETE", group, nil, 400)
	mediaCall(t, s, "DELETE", group+"?count=1&confirmed=true", nil, 400)
	mediaCall(t, s, "GET", record+"/file", nil, 200)
	mediaCall(t, s, "DELETE", record, nil, 200)
	mediaCall(t, s, "GET", base+"/source/file", nil, 404)
	// Fail the second SQL operation. Every track and its archive flag must
	// remain visible after the group removal rolls back.
	for _, clip := range clips {
		if _, e := s.db.Exec("INSERT INTO library_entries(item_id,updated_at) VALUES(?,0)", "audio:"+str(obj(clip), "id")); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := s.db.Exec("CREATE TRIGGER stop_track_delete BEFORE DELETE ON library_entries WHEN OLD.item_id='audio:" + str(obj(clips[1]), "id") + "' BEGIN SELECT RAISE(ABORT,'fixture'); END"); e != nil {
		t.Fatal(e)
	}
	mediaCall(t, s, "DELETE", group+"?confirmed=true", nil, 400)
	if _, e := s.db.Exec("DROP TRIGGER stop_track_delete"); e != nil {
		t.Fatal(e)
	}
	if len(list(mediaResponse(t, s, "GET", group, nil)["clips"])) != 2 ||
		mediaResponse(t, s, "GET", base, nil)["archived"] != true {
		t.Fatal("incomplete rollback")
	}
	out := mediaResponse(t, s, "DELETE", group+"?count=2&confirmed=true", nil)
	if num(out, "deleted") != 2 {
		t.Fatal(out)
	}
	mediaCall(t, s, "GET", base+"/file", nil, 404)
	var n int
	if e := s.db.QueryRow("SELECT count(*) FROM library_entries WHERE item_id LIKE 'audio:%'").Scan(&n); e != nil ||
		n != 0 {
		t.Fatal(e, n)
	}
}
