package native

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/studio"
)

const (
	imageAPI = "/api/inference/images/"
	audioAPI = "/api/inference/audio/"
	videoAPI = "/api/inference/video/"
	styleAPI = videoAPI + "restyle"
)

func mediaCall(t *testing.T, s *Service, method, path string, body any, want int, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	var src io.Reader
	switch v := body.(type) {
	case []byte:
		src = bytes.NewReader(v)
	case M:
		src = strings.NewReader(encode(v))
		headers = append(headers, "Content-Type", "application/json")
	case nil:
	default:
		t.Fatal("invalid test request")
	}
	r := httptest.NewRequest(method, path, src)
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	if !s.Handle(rec, r, nil, 0) {
		t.Fatalf("%s falls through to Studio", path)
	}
	if rec.Code != want {
		t.Fatalf("%s %s returned HTTP %d, expected %d, %.400s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}
func mediaResponse(t *testing.T, s *Service, method, path string, body any, headers ...string) M {
	t.Helper()
	b := mediaCall(t, s, method, path, body, 200, headers...).Body.Bytes()
	var m M
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		t.Fatalf("invalid response to %s: %v %.100q", path, err, b)
	}
	return m
}
func mediaFixture(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 32, 16))
	for x := 0; x < 32; x++ {
		for y := 0; y < 16; y++ {
			img.Set(x, y, color.RGBA{byte(x * 8), byte(y * 16), byte((x / 8) * 64), 255})
		}
	}
	b, err := encodeMediaPNG(img)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func waveFixture() []byte {
	wav := mediaWave{8000, 1, make([]byte, 16000)}
	binary.LittleEndian.PutUint16(wav.pcm, 32767)
	binary.LittleEndian.PutUint16(wav.pcm[2:], 32768)
	return wav.bytes()
}
func mediaServer(t *testing.T, s *Service, handler http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	provider, err := s.providers(httptest.NewRequest("POST", "/api/providers/", nil), "", M{"provider_type": "custom", "display_name": "test", "base_url": srv.URL + "/v1", "is_enabled": true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return str(obj(provider), "id")
}
func awaitMedia(t *testing.T, s *Service, path string) M {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		task := mediaResponse(t, s, "GET", path, nil)
		if task["active"] == false && task["phase"] != nil {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout %s", path)
	return nil
}

func TestMediaGalleryProjectAndIsolation(t *testing.T) {
	s := testService(t)
	const root = imageAPI + "gallery"
	src := mediaFixture(t)
	mediaCall(t, s, "POST", root+"/import", []byte("invalid"), 400)
	rec := mediaResponse(t, s, "POST", root+"/import?name="+url.QueryEscape("../示例.png"), src)
	if rec["prompt"] != "示例.png" || num(rec, "width") != 32 || !mediaID.MatchString(str(rec, "id")) {
		t.Fatal(rec)
	}
	item := root + "/" + str(rec, "id")
	mediaResponse(t, s, "POST", root+"/import?name=next.png", src)
	pinned := mediaResponse(t, s, "PATCH", item, M{"pinned": true})
	if pinned["pinned"] != true {
		t.Fatal(pinned)
	}
	page := mediaResponse(t, s, "GET", root+"?limit=1", nil)
	if page["has_more"] != true || obj(list(page["images"])[0])["id"] != rec["id"] {
		t.Fatal(page)
	}
	data := mediaCall(t, s, "GET", item+"/file", nil, 200).Body.Bytes()
	meta, err := readPNGMedia(bytes.NewReader(data))
	if err != nil || meta["prompt"] != "示例.png" {
		t.Fatal(err, meta)
	}
	part := mediaCall(t, s, "GET", item+"/file", nil, 206, "Range", "bytes=1-6")
	if !bytes.Equal(data[1:7], part.Body.Bytes()) {
		t.Fatal("range did not match")
	}
	thumb := mediaCall(t, s, "GET", item+"/file?thumb=12", nil, 200)
	preview, err := decodeMediaImage(thumb.Body.Bytes())
	if err != nil || preview.Bounds().Dx() != 12 || preview.Bounds().Dy() != 6 {
		t.Fatal(err)
	}
	mediaCall(t, s, "GET", item+"/file?thumb=5000", nil, 400)
	archived := mediaResponse(t, s, "PATCH", item, M{"archived": true})
	if archived["archived"] != true || archived["pinned"] != true {
		t.Fatal(archived)
	}
	if rows := list(mediaResponse(t, s, "GET", root+"?archived=true", nil)["images"]); len(rows) != 1 {
		t.Fatal(rows)
	}
	libID := "image:" + str(rec, "id")
	if lib, err := s.libraryItem(t.Context(), libID); err != nil || lib["archived"] != true {
		t.Fatal("archive state lost in library", lib, err)
	}
	mediaResponse(t, s, "PATCH", "/api/library/items", M{"id": libID, "favorite": true, "name": "测试收藏"})
	if !slices.Contains(list(mediaResponse(t, s, "GET", "/api/library/favorites", nil)["ids"]), any(libID)) {
		t.Fatal("favorite not stored")
	}
	project := mediaResponse(t, s, "POST", "/api/chat/projects", M{"id": "gallery", "name": "图库"})
	link := mediaResponse(t, s, "POST", item+"/project", M{"project_id": project["id"]})
	path := str(link, "path")
	if filepath.Base(path) != str(rec, "id")+".png" || filepath.Base(filepath.Dir(path)) != "images" {
		t.Fatal(link)
	}
	if again := mediaResponse(t, s, "POST", item+"/project", M{"project_id": project["id"]}); again["already"] != true {
		t.Fatal(again)
	}
	var locked atomic.Bool
	s.OwnerActive = func() bool { return !locked.Load() }
	locked.Store(true)
	mediaCall(t, s, "GET", item+"/file", nil, 403)
	mediaCall(t, s, "DELETE", item, nil, 403)
	mediaCall(t, s, "POST", root+"/import", src, 403)
	locked.Store(false)
	mediaCall(t, s, "DELETE", item, nil, 200)
	mediaCall(t, s, "GET", item+"/file", nil, 404)
	if _, err = s.libraryItem(t.Context(), libID); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted original appeared in library", err)
	}
	var refs int
	if err = s.db.QueryRow("SELECT count(*) FROM library_entries WHERE item_id=?", libID).Scan(&refs); err != nil || refs != 0 {
		t.Fatal("orphaned library overlay", refs, err)
	}
	copied, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(copied, data) {
		t.Fatal("copied asset changed", err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(path, join(s.workspaceLocation("images"), "outside.png")); err != nil {
			t.Fatal(err)
		}
		mediaCall(t, s, "GET", root+"/outside/file", nil, 404)
		mediaCall(t, s, "DELETE", root+"/outside", nil, 404)
	}
	if e := os.WriteFile(join(s.workspaceLocation("images"), "loose.png"), src, 0600); e != nil {
		t.Fatal(e)
	}
	mediaCall(t, s, "DELETE", root+"/loose", nil, 404)
	mediaCall(t, s, "GET", root+"/../file", nil, 404)
}
func TestMediaWaveAndVoices(t *testing.T) {
	s := testService(t)
	src := waveFixture()
	info := mediaResponse(t, s, "POST", audioAPI+"inputs?name=voice.wav", src)
	ref := M{"input_id": info["id"]}
	trim := mediaResponse(t, s, "POST", audioAPI+"inputs/trim", M{"source": ref, "start_s": 0.25, "end_s": 0.75})
	if trim["duration_s"] != 0.5 {
		t.Fatal(trim)
	}
	mediaCall(t, s, "POST", audioAPI+"inputs/trim", M{"source": ref, "start_s": -0.1, "end_s": 1}, 400)
	stats := mediaResponse(t, s, "POST", audioAPI+"analyze", ref)
	if num(stats, "clipped_samples") != 2 || num(stats, "sample_rate") != 8000 || num(stats, "duration_s") != 1 || stats["rms_dbfs"] == nil {
		t.Fatal(stats)
	}
	voice := mediaResponse(t, s, "POST", audioAPI+"voices", M{"name": " 声音 ", "source": ref, "language": "zh", "transcript": "你好"})
	if num(voice, "sample_rate") != 24000 || voice["name"] != "声音" {
		t.Fatal(voice)
	}
	mediaCall(t, s, "DELETE", audioAPI+"inputs/"+str(info, "id"), nil, 200)
	mediaCall(t, s, "POST", audioAPI+"analyze", ref, 404)
	item := audioAPI + "voices/" + str(voice, "id")
	patched := mediaResponse(t, s, "PATCH", item, M{"name": "新名称"})
	if patched["name"] != "新名称" || patched["transcript"] != "你好" {
		t.Fatal(patched)
	}
	mediaCall(t, s, "PATCH", item, M{"name": " "}, 400)
	wave, err := readMediaWave(mediaCall(t, s, "GET", item+"/file", nil, 200).Body.Bytes())
	if err != nil || wave.duration() != 1 || wave.rate != 24000 {
		t.Fatal(err)
	}
	mediaCall(t, s, "POST", audioAPI+"analyze", M{"voice_id": voice["id"], "input_id": info["id"]}, 400)
	mediaCall(t, s, "DELETE", item, nil, 200)
	if len(list(mediaResponse(t, s, "GET", audioAPI+"voices", nil)["voices"])) != 0 {
		t.Fatal("deleted voice listed")
	}
	malformed := slices.Clone(src)
	binary.LittleEndian.PutUint32(malformed[16:], ^uint32(0))
	if _, err := readMediaWave(malformed); err == nil {
		t.Fatal("accepted damaged RIFF")
	}
	empty := mediaWave{8000, 1, make([]byte, 2)}.analyze()
	if empty["peak_dbfs"] != nil || empty["rms_dbfs"] != nil {
		t.Fatal(empty)
	}
}
func TestMediaSystemSpeech(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS system speech")
	}
	s := testService(t)
	var voices []M
	if json.Unmarshal(mediaCall(t, s, "GET", audioAPI+"system-voices", nil, 200).Body.Bytes(), &voices) != nil || len(voices) == 0 {
		t.Fatal("missing system voices")
	}
	mediaResponse(t, s, "POST", audioAPI+"load", M{"model_path": systemSpeech, "load_token": "say"})
	result := mediaResponse(t, s, "POST", audioAPI+"run", M{"model": systemSpeech, "workflow": "speak", "text": "test one", "speed": 1.0})
	items := list(result["clips"])
	if len(items) != 1 {
		t.Fatal(result)
	}
	data := mediaCall(t, s, "GET", audioAPI+"gallery/"+str(obj(items[0]), "id")+"/file", nil, 200).Body.Bytes()
	audio, err := readMediaWave(data)
	if err != nil || audio.duration() < 0.1 || audio.analyze()["rms_dbfs"] == nil {
		t.Fatal(err, audio.duration())
	}
	mediaCall(t, s, "POST", audioAPI+"run", M{"model": systemSpeech, "workflow": "speak", "text": "test", "voice": "not-a-voice"}, 400)
	mediaResponse(t, s, "POST", audioAPI+"unload", M{"model_path": systemSpeech})
}
func TestMediaAudioProviderAndTranscript(t *testing.T) {
	s := testService(t)
	raw := waveFixture()
	var tempfile string
	var gotSource atomic.Bool
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/audio/speech":
			var v M
			json.NewDecoder(r.Body).Decode(&v)
			if v["model"] != "voice" || v["input"] != "测试" {
				t.Error(v)
			}
			if path := str(v, "voice_ref"); path != "" {
				b, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(b, raw) {
					t.Error("invalid clip", err)
				}
				tempfile = path
				gotSource.Store(true)
			}
			w.Write(raw)
		case "/v1/tasks/run":
			var v M
			json.NewDecoder(r.Body).Decode(&v)
			if str(v, "audio") == "" {
				t.Error(v)
			}
			b64 := base64.StdEncoding.EncodeToString(raw)
			json.NewEncoder(w).Encode(M{"named_audio_outputs": []M{{"id": "a", "audio": b64}, {"id": "b", "audio": b64}}})
		case "/v1/audio/transcriptions":
			f, _, err := r.FormFile("file")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			data, _ := io.ReadAll(f)
			if !bytes.Equal(raw, data) || r.FormValue("response_format") != "diarized_json" || r.FormValue("prompt") != "测试" {
				t.Error("transcription form")
			}
			json.NewEncoder(w).Encode(M{"text": "Hello", "language": "en", "segments": []M{{"speaker": "A", "start": 0, "end": 0.5, "text": "Hello"}}})
		default:
			t.Errorf("unexpected %s", r.URL.Path)
			w.WriteHeader(400)
		}
	})
	info := mediaResponse(t, s, "POST", audioAPI+"inputs?name=source.wav", raw)
	ref := M{"input_id": info["id"]}
	mediaCall(t, s, "POST", audioAPI+"speech", M{"provider_id": provider, "model": "voice", "input": "测试"}, 200)
	clip := mediaResponse(t, s, "POST", audioAPI+"run", M{"provider_id": provider, "model": "voice", "workflow": "clone", "text": "测试", "inputs": M{"reference": ref}})
	if len(list(clip["clips"])) != 1 || !gotSource.Load() {
		t.Fatal(clip)
	}
	if _, err := os.Stat(tempfile); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left temporary file", err)
	}
	separated := mediaResponse(t, s, "POST", audioAPI+"run", M{"provider_id": provider, "model": "sep", "workflow": "separate", "inputs": M{"source": ref}})
	if len(list(separated["clips"])) != 2 {
		t.Fatal(separated)
	}
	mediaCall(t, s, "POST", audioAPI+"run", M{"provider_id": provider, "model": "sep", "workflow": "separate", "inputs": M{"source": ref}, "options": M{"file": "/private"}}, 400)
	transcribed := mediaCall(t, s, "POST", audioAPI+"transcribe/source", M{"provider_id": provider, "model": "speech", "source": ref, "speakers": true, "speaker_accent": "测试"}, 200, "Accept", "application/x-ndjson")
	var first, last M
	d := json.NewDecoder(transcribed.Body)
	if d.Decode(&first) != nil || d.Decode(&last) != nil || first["type"] != "progress" || last["type"] != "complete" {
		t.Fatal(first, last)
	}
	record := obj(last["record"])
	if record["text"] != "Hello" || len(list(record["speakers"])) != 1 {
		t.Fatal(record)
	}
	item := audioAPI + "transcripts/" + str(record, "id")
	mediaResponse(t, s, "PATCH", item, M{"speaker_names": M{"A": "甲"}})
	mediaCall(t, s, "PATCH", item, M{"speaker_names": M{"X": "乙"}}, 400)
	saved := mediaResponse(t, s, "GET", item, nil)
	if obj(saved["speaker_names"])["A"] != "甲" || len(list(saved["segments"])) != 1 {
		t.Fatal(saved)
	}
	mediaResponse(t, s, "PATCH", item, M{"archived": true})
	archive := list(mediaResponse(t, s, "GET", audioAPI+"transcripts?archived=true", nil)["transcripts"])
	if len(archive) != 1 || obj(archive[0])["segments"] != nil {
		t.Fatal(archive)
	}
	mediaResponse(t, s, "DELETE", item, nil)
}

func TestMediaNeverFallsThroughToStudio(t *testing.T) {
	s := testService(t)
	var calls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(502) }))
	defer backend.Close()
	c, err := studio.NewClient(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.db.Exec("INSERT INTO llm_providers(id,provider_type,display_name,base_url,is_enabled,created_at,updated_at) VALUES ('legacy','legacy','legacy','http://127.0.0.1:1/v1',1,'1','1')"); err != nil {
		t.Fatal(err)
	}
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(M{"data": []M{{"id": "voice"}}})
	})
	for _, path := range []string{"/api/inference/media/catalog", "/api/inference/media/engines", "/api/inference/media/providers", imageAPI + "queue", imageAPI + "gallery", videoAPI + "status", videoAPI + "queue", styleAPI + "/status", audioAPI + "catalog", audioAPI + "status", audioAPI + "stt/status", audioAPI + "inputs", audioAPI + "voices", audioAPI + "transcripts", "/api/providers/" + provider + "/speech-models", "/api/models/diffusion-loras", "/api/models/diffusion-controlnets"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("X-BQ-Studio", "1")
		rec := httptest.NewRecorder()
		if !OwnerRoute(path) || !s.Handle(rec, r, c, 123) || rec.Code != 200 {
			t.Fatalf("incorrect local dispatch %s %d %.150s", path, rec.Code, rec.Body)
		}
		if strings.HasSuffix(path, "/media/providers") && (!strings.Contains(rec.Body.String(), provider) || strings.Contains(rec.Body.String(), "legacy") || strings.Contains(rec.Body.String(), "base_url")) {
			t.Fatal("incorrect media provider list", rec.Body)
		}
	}
	for _, path := range []string{imageAPI + "invalid", audioAPI + "invalid", videoAPI + "invalid", "/api/inference/media/invalid"} {
		rec := httptest.NewRecorder()
		if !s.Handle(rec, httptest.NewRequest("POST", path, nil), c, 123) || rec.Code != 404 {
			t.Fatalf("invalid path passed through %s", path)
		}
	}
	s.OwnerActive = func() bool { return false }
	for _, path := range []string{imageAPI + "gallery", videoAPI + "status", audioAPI + "stt/download", audioAPI + "stt/download-status", styleAPI + "/status", "/api/inference/media/providers"} {
		rec := httptest.NewRecorder()
		if !s.Handle(rec, httptest.NewRequest("GET", path, nil), c, 123) || rec.Code != 403 {
			t.Fatal(path, rec.Code)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("unexpected %d Studio requests", calls.Load())
	}
}
func TestMediaArchivedAssetIntegrity(t *testing.T) {
	s := testService(t)
	rec := mediaResponse(t, s, "POST", audioAPI+"gallery/import", waveFixture())
	item := audioAPI + "gallery/" + str(rec, "id")
	mediaResponse(t, s, "PATCH", item, M{"archived": true})
	dir := s.workspaceLocation("audio")
	privateSource := join(dir, str(rec, "id")+".source.wav")
	if err := os.WriteFile(privateSource, waveFixture(), 0600); err != nil {
		t.Fatal(err)
	}
	path := join(dir, ".flags.json")
	valid, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const corrupt = `{"version":1,"items":{"reserved":{"archived":"damaged"}}}`
	if err := os.WriteFile(path, []byte(corrupt), 0600); err != nil {
		t.Fatal(err)
	}
	mediaCall(t, s, "DELETE", item, nil, 400)
	untouched, err := os.ReadFile(path)
	if err != nil || string(untouched) != corrupt {
		t.Fatal("replaced corrupt flags", err)
	}
	if _, err = os.Stat(join(dir, str(rec, "id")+".wav")); err != nil {
		t.Fatal("removed archived clip", err)
	}
	if _, err = os.Stat(privateSource); err != nil {
		t.Fatal("removed source before validation", err)
	}
	if err := os.WriteFile(path, valid, 0600); err != nil {
		t.Fatal(err)
	}
	mediaCall(t, s, "DELETE", item, nil, 200)
	if _, err = os.Stat(privateSource); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("left private source behind", err)
	}
}

func TestMediaAudioTaskContracts(t *testing.T) {
	s := testService(t)
	wav := waveFixture()
	input := mediaResponse(t, s, "POST", audioAPI+"inputs", wav)
	ref := M{"input_id": input["id"]}
	var steps atomic.Int32
	server := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		var top M
		if r.URL.Path != "/v1/tasks/run" || json.NewDecoder(r.Body).Decode(&top) != nil {
			t.Error("invalid task request")
			w.WriteHeader(400)
			return
		}
		req := obj(top["request"])
		switch top["model"] {
		case "FireRedAudio":
			opts := obj(top["options"])
			n := steps.Add(1)
			f := str(top, "audio")
			b, err := os.ReadFile(f)
			if err != nil || !bytes.Equal(b, wav) || opts["template_name"] != "semantic_edit" || n == 2 && filepath.Base(f) != "step-0.wav" || n == 1 && opts["instruction"] != "first" || n == 2 && opts["instruction"] != "second" {
				t.Error("broken edit chain")
			}
		case "Vevo2":
			if str(req, "source_audio") == "" || str(req, "target_voice") == "" || req["route"] != "style_converted_vc" || req["target_text"] != "source" {
				t.Error("conversion fields")
			}
		case "sound":
			if req["duration_seconds"] != 1.5 || req["text"] != "test effect" {
				t.Error("sound fields")
			}
		default:
			t.Error("unexpected task")
		}
		w.Write(wav)
	})
	mediaResponse(t, s, "POST", audioAPI+"run", M{"provider_id": server, "workflow": "edit", "model": "FireRedAudio", "text": "sample", "inputs": M{"source": ref}, "edit": M{"instructions": []string{"first", "second"}}})
	if steps.Load() != 2 {
		t.Fatal("edit sequence did not run both steps")
	}
	mediaResponse(t, s, "POST", audioAPI+"run", M{"provider_id": server, "workflow": "convert", "model": "Vevo2", "inputs": M{"source": ref, "target": ref, "source_text": "source"}, "convert": M{"style": "target", "mode": "speech"}})
	mediaResponse(t, s, "POST", audioAPI+"run", M{"provider_id": server, "workflow": "music", "mode": "sfx", "model": "sound", "text": "test effect", "duration_s": 1.5})
	if clips := list(mediaResponse(t, s, "GET", audioAPI+"gallery", nil)["audio"]); len(clips) != 3 {
		t.Fatal("saved intermediate step", clips)
	}
}
