package native

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
)

func TestMediaProviderPicturesQueueAndRecipe(t *testing.T) {
	s := testService(t)
	src := mediaFixture(t)
	encoded := base64.StdEncoding.EncodeToString(src)
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("unexpected %s", r.Method)
		}
		calls.Add(1)
		switch r.URL.Path {
		case "/v1/images/generations":
			var data M
			json.NewDecoder(r.Body).Decode(&data)
			if data["model"] != "paint" || data["response_format"] != "b64_json" {
				t.Error(data)
			}
			switch data["prompt"] {
			case "block":
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
			case "redirect":
				json.NewEncoder(w).Encode(M{"data": []M{{"url": "http://invalid.test/path"}}})
				return
			case "reject":
				w.WriteHeader(422)
				return
			}
		case "/v1/images/edits":
			f, _, err := r.FormFile("image")
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			b, _ := io.ReadAll(f)
			if !bytes.Equal(b, src) || r.FormValue("model") != "paint" {
				t.Error("edit request")
			}
		default:
			t.Errorf("unexpected media path %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		json.NewEncoder(w).Encode(M{"data": []M{{"b64_json": encoded}}})
	})
	defer close(release)
	prompt := func(text string) M {
		return M{"provider_id": provider, "model": "paint", "prompt": text, "cancel_id": text}
	}
	pic, err := s.recipeImage(t.Context(), prompt("recipe"))
	if err != nil || !bytes.Equal(pic, src) {
		t.Fatal(err)
	}
	if len(list(mediaResponse(t, s, "GET", imageAPI+"gallery", nil)["images"])) != 0 {
		t.Fatal("recipe published to gallery")
	}
	edit := prompt("edit")
	edit["init_image"] = "data:image/png;base64," + encoded
	if len(list(mediaResponse(t, s, "POST", imageAPI+"generate", edit)["images"])) != 1 {
		t.Fatal("edit lost")
	}
	mediaCall(t, s, "POST", imageAPI+"generate", prompt("redirect"), 400)
	mediaCall(t, s, "POST", imageAPI+"generate", prompt("reject"), http.StatusUnprocessableEntity)
	mediaResponse(t, s, "POST", imageAPI+"queue", prompt("block"))
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("queue did not start")
	}
	if !s.mediaBusy() {
		t.Fatal("active job not reported")
	}
	for _, id := range []string{"first", "second"} {
		mediaResponse(t, s, "POST", imageAPI+"queue", prompt(id))
	}
	mediaCall(t, s, "POST", imageAPI+"queue", prompt("first"), 400)
	mediaResponse(t, s, "POST", imageAPI+"queue/second/move", M{"index": 0})
	jobs := list(mediaResponse(t, s, "GET", imageAPI+"queue", nil)["jobs"])
	if len(jobs) < 3 || obj(jobs[1])["id"] != "second" {
		t.Fatal(jobs)
	}
	mediaResponse(t, s, "POST", imageAPI+"queue/first/cancel", M{})
	mediaResponse(t, s, "POST", imageAPI+"generate/cancel", M{"cancel_id": "block"})
	for id, state := range map[string]string{"block": "cancelled", "first": "cancelled", "second": "completed"} {
		task := awaitMedia(t, s, imageAPI+"generate-progress?cancel_id="+id)
		if task["status"] != state {
			t.Fatal(task)
		}
	}
	if calls.Load() != 6 {
		t.Fatal(calls.Load())
	}
	if rows := list(mediaResponse(t, s, "GET", imageAPI+"gallery", nil)["images"]); len(rows) != 2 {
		t.Fatal(rows)
	}
}
func TestMediaLocalCLIs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixtures")
	}
	s := testService(t)
	dir := t.TempDir()
	t.Setenv("BQTRAIN_MEDIA_BIN", dir)
	t.Setenv("MEDIA_CHILD_FORBIDDEN", "sensitive")
	write := func(name string, data []byte) string {
		path := join(dir, name)
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	img := mediaFixture(t)
	write("test.png", img)
	weight := write("picture.gguf", []byte("GGUFpayload"))
	whisper := write("speech.bin", []byte("lmggpayload"))
	write("sd-cli", []byte(`#!/bin/sh
test -z "$MEDIA_CHILD_FORBIDDEN" || exit 1
test "$1" = --mode && test "$2" = img_gen || exit 2
echo 'step 1 / 2'
while [ "$1" != --output ]; do test "$#" -gt 1 || exit 3; shift; done
cp "$(dirname "$0")/test.png" "$2"
`))
	write("whisper-cli", []byte(`#!/bin/sh
test -z "$MEDIA_CHILD_FORBIDDEN" || exit 1
test "$1" = -m && test "$3" = -f && test -s "$4" || exit 2
case " $* " in *" -ng "*) ;; *) exit 4 ;; esac
while [ "$1" != -of ]; do test "$#" -gt 1 || exit 3; shift; done
echo '{"result":{"language":"en"},"transcription":[{"text":"test","offsets":{"from":0,"to":500}}]}' > "$2.json"
`))
	body := M{"model_path": weight, "load_token": "image"}
	plan := mediaResponse(t, s, "POST", imageAPI+"download-plan", body)
	if num(plan, "required_bytes") == 0 || num(plan, "total_bytes") != 0 {
		t.Fatal(plan)
	}
	status := mediaResponse(t, s, "POST", imageAPI+"load", body)
	if status["loaded"] != true || status["load_id"] != "image" {
		t.Fatal(status)
	}
	mediaCall(t, s, "POST", imageAPI+"generate", M{"prompt": "ok", "expected_load_id": "stale"}, 400)
	mediaCall(t, s, "POST", imageAPI+"generate", M{"prompt": "<lora:bad:1>"}, 400)
	out := mediaResponse(
		t,
		s,
		"POST",
		imageAPI+"generate",
		M{
			"prompt":           "test",
			"seed":             9,
			"batch_size":       2,
			"expected_load_id": "image",
			"hires":            M{"scale": 2, "denoise": 0.2},
		},
	)
	if items := list(out["images"]); len(items) != 2 || num(obj(items[1]), "seed") != 10 {
		t.Fatal(out)
	}
	axes := M{
		"x": M{"field": "steps", "values": []int{3, 6}},
		"y": M{"field": "prompt_sr", "values": []string{"red", "blue"}},
	}
	grid := mediaResponse(t, s, "POST", imageAPI+"generate", M{"prompt": "red square", "xy": axes})
	cells := list(grid["images"])
	if num(obj(grid["grid"]), "width") < 140 || len(cells) != 4 || obj(cells[2])["prompt"] != "blue square" ||
		obj(cells[0])["seed"] != obj(cells[3])["seed"] ||
		num(obj(cells[1]), "steps") != 6 {
		t.Fatal(grid)
	}
	mediaCall(t, s, "POST", imageAPI+"queue", M{"prompt": "red square", "batch_size": 2, "xy": axes}, 400)
	mediaCall(t, s, "POST", imageAPI+"queue", M{"prompt": "unknown", "xy": axes}, 400)
	axes["x"] = M{"field": "seed", "values": make([]int, 33)}
	mediaCall(t, s, "POST", imageAPI+"queue", M{"prompt": "red square", "xy": axes}, 400)
	frame, mask, err := mediaOutpaint(base64.StdEncoding.EncodeToString(img), 48, 32)
	if err != nil || frame == "" {
		t.Fatal(err)
	}
	raw, err := mediaBase64(mask, mediaPictureMax)
	if err != nil {
		t.Fatal(err)
	}
	picture, err := decodeMediaImage(raw)
	if err != nil {
		t.Fatal(err)
	}
	edge, _, _, _ := picture.At(0, 0).RGBA()
	centre, _, _, _ := picture.At(24, 16).RGBA()
	if edge == 0 || centre != 0 {
		t.Fatal("outpaint mask")
	}
	mediaCall(t, s, "POST", imageAPI+"unload", M{"expected_load_id": "stale"}, 400)
	mediaResponse(t, s, "POST", imageAPI+"unload", M{"expected_load_id": "image"})
	mediaCall(t, s, "POST", imageAPI+"generate", M{"prompt": "test"}, 400)
	if v := agentAPI(t, s, "GET", "settings/stt-device", nil, 200); v["device"] != "auto" {
		t.Fatal(v)
	}
	agentAPI(t, s, "PUT", "settings/stt-device", M{"device": "invalid"}, 400)
	agentAPI(t, s, "PUT", "settings/stt-device", M{"device": "cpu"}, 200)
	if v := agentAPI(t, s, "GET", "settings/stt-device", nil, 200); v["device"] != "cpu" {
		t.Fatal(v)
	}
	mediaResponse(t, s, "POST", audioAPI+"stt/load", M{"model": whisper, "engine": "gguf", "device": "auto"})
	if x := s.selectedMedia("stt"); len(x.args) != 0 {
		t.Fatal(x)
	}
	mediaResponse(t, s, "POST", audioAPI+"stt/unload?engine=gguf&model="+url.QueryEscape(whisper), nil)
	mediaResponse(t, s, "POST", audioAPI+"stt/load", M{"model": whisper, "engine": "gguf", "device": "default"})
	stt := mediaResponse(t, s, "GET", audioAPI+"stt/status", nil)
	if obj(stt["gguf"])["loaded_model"] != whisper || obj(stt["gguf"])["device"] != "cpu" {
		t.Fatal(stt)
	}
	src := mediaResponse(t, s, "POST", audioAPI+"inputs", waveFixture())
	transcribed := mediaResponse(
		t,
		s,
		"POST",
		audioAPI+"transcribe/source",
		M{"model": whisper, "timestamps": true, "source": M{"input_id": src["id"]}},
	)
	if transcribed["text"] != "test" || len(list(transcribed["segments"])) != 1 ||
		obj(list(transcribed["segments"])[0])["end"] != 0.5 {
		t.Fatal(transcribed)
	}
	rawReply := mediaResponse(
		t,
		s,
		"POST",
		audioAPI+"transcribe/raw?engine=gguf&model="+url.QueryEscape(whisper),
		waveFixture(),
	)
	if rawReply["text"] != "test" {
		t.Fatal(rawReply)
	}
	if len(list(mediaResponse(t, s, "GET", audioAPI+"transcripts", nil)["transcripts"])) != 1 {
		t.Fatal("raw dictation filled history")
	}
	mediaResponse(t, s, "POST", audioAPI+"stt/unload?engine=gguf&model="+url.QueryEscape(whisper), nil)
}
func multipartRestyle(t *testing.T, video []byte, n int, fields M) ([]byte, string) {
	t.Helper()
	var b bytes.Buffer
	body := multipart.NewWriter(&b)
	if len(video) > 0 {
		p, err := body.CreateFormFile("video", "test.mp4")
		if err != nil {
			t.Fatal(err)
		}
		p.Write(video)
	}
	for i := n; i > 0; i-- {
		p, err := body.CreateFormFile("frames", fmt.Sprintf("frame-%03d.png", i))
		if err != nil {
			t.Fatal(err)
		}
		p.Write(mediaFixture(t))
	}
	for k, v := range fields {
		if err := body.WriteField(k, fmt.Sprint(v)); err != nil {
			t.Fatal(err)
		}
	}
	if err := body.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes(), body.FormDataContentType()
}
func TestMediaRestylePreview(t *testing.T) {
	s := testService(t)
	data, header := multipartRestyle(t, nil, 4, nil)
	mediaCall(t, s, "POST", styleAPI+"/preview", data, 400, "Content-Type", header)
	data, header = multipartRestyle(t, nil, 7, nil)
	preview := mediaResponse(t, s, "POST", styleAPI+"/preview", data, "Content-Type", header)
	if num(preview, "frames") != 5 || num(preview, "width") != 832 || num(preview, "height") != 480 ||
		preview["frame_jpeg"] == preview["edges_jpeg"] {
		t.Fatal("invalid edge preview")
	}
	for _, key := range []string{"frame_jpeg", "edges_jpeg"} {
		b, err := mediaBase64(str(preview, key), mediaPictureMax)
		if err != nil {
			t.Fatal(err)
		}
		img, err := decodeMediaImage(b)
		if err != nil || img.Bounds().Dx() != 832 {
			t.Fatal(err)
		}
	}
}
func TestMediaClipToolsAndRestyle(t *testing.T) {
	if mediaBinary("ffmpeg") == "" || mediaBinary("ffprobe") == "" {
		t.Skip("set BQTRAIN_MEDIA_BIN to FFmpeg and ffprobe directory")
	}
	s := testService(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "test.mp4")
	_, err := mediaExec(
		t.Context(),
		dir,
		"ffmpeg",
		nil,
		"-nostdin",
		"-v",
		"error",
		"-f",
		"lavfi",
		"-i",
		"color=c=blue:s=96x64:r=30:d=0.5",
		"-f",
		"lavfi",
		"-i",
		"anullsrc=r=24000:cl=mono",
		"-shortest",
		"-t",
		"0.5",
		"-c:v",
		"libx264",
		"-pix_fmt",
		"yuv420p",
		"-c:a",
		"aac",
		file,
	)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	record := mediaResponse(t, s, "POST", videoAPI+"gallery/import?name=clip.mp4", data)
	if num(record, "width") != 96 || num(record, "fps") != 30 {
		t.Fatal(record)
	}
	root := videoAPI + "gallery/" + str(record, "id")
	for path, mime := range map[string]string{"/frame?at=0.25": "image/png", "/export?format=gif": "image/gif", "/export?format=webm": "video/webm"} {
		rec := mediaCall(t, s, "GET", root+path, nil, 200)
		if rec.Header().Get("Content-Type") != mime || rec.Body.Len() == 0 {
			t.Fatal(path)
		}
	}
	thumb, err := decodeMediaImage(mediaCall(t, s, "GET", root+"/frame?at=0.1&max_px=48", nil, 200).Body.Bytes())
	if err != nil || thumb.Bounds().Dx() != 48 || thumb.Bounds().Dy() != 32 {
		t.Fatal("frame thumbnail", err)
	}
	mediaCall(t, s, "GET", root+"/frame?at=99", nil, 400)
	clip := mediaResponse(t, s, "POST", root+"/audio-input", M{"start_s": 0.1, "end_s": 0.3})
	if num(clip, "sample_rate") != 24000 || mediaFloat(clip, "duration_s", 0) < 0.19 {
		t.Fatal(clip)
	}
	body, header := multipartRestyle(t, data, 0, nil)
	preview := mediaResponse(t, s, "POST", styleAPI+"/preview", body, "Content-Type", header)
	if num(preview, "frames") != 13 {
		t.Fatal(num(preview, "frames"))
	}
	provider := mediaServer(t, s, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/videos":
			if r.FormValue("seconds") != "4" || r.FormValue("prompt") != "test" {
				t.Error("video payload")
			}
			json.NewEncoder(w).Encode(M{"id": "videoid", "status": "completed"})
		case "/v1/videos/videoid/content":
			w.Write(data)
		case "/sdcpp/v1/vid_gen":
			var req M
			json.NewDecoder(r.Body).Decode(&req)
			if len(list(req["control_frames"])) != 5 || num(req, "seed") != 42 || req["prompt"] != "test" {
				t.Error("invalid control frames")
			}
			json.NewEncoder(w).Encode(M{"id": "generated"})
		case "/sdcpp/v1/jobs/generated":
			json.NewEncoder(w).
				Encode(M{"status": "completed", "result": M{"media_url": "/sdcpp/v1/jobs/generated/media"}})
		case "/sdcpp/v1/jobs/generated/media":
			w.Write(data)
		default:
			t.Errorf("unknown path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	started := mediaResponse(
		t,
		s,
		"POST",
		videoAPI+"generate",
		M{"provider_id": provider, "model": "video", "seconds": 4, "prompt": "test"},
	)
	done := awaitMedia(t, s, videoAPI+"generate-progress?video_id="+str(started, "video_id"))
	if done["status"] != "completed" || str(obj(done["video"]), "id") == "" {
		t.Fatal(done)
	}
	for _, cfg := range []M{{"filter": "ink"}, {"provider_id": provider, "prompt": "test", "seed": 42}} {
		body, header = multipartRestyle(t, nil, 5, cfg)
		run := mediaResponse(t, s, "POST", styleAPI, body, "Content-Type", header)
		done = awaitMedia(t, s, styleAPI+"/progress")
		if done["phase"] != "done" || done["id"] != run["id"] || str(obj(done["video"]), "id") == "" {
			t.Fatal(done)
		}
		for _, clip := range []string{"input", "control", "output"} {
			b := mediaCall(
				t,
				s,
				"GET",
				styleAPI+"/"+str(run, "id")+"/"+clip+".mp4",
				nil,
				206,
				"Range",
				"bytes=0-15",
			).Body.Bytes()
			if len(b) != 16 || !bytes.Contains(b, []byte("ftyp")) {
				t.Fatal(clip)
			}
		}
		mediaResponse(t, s, "POST", styleAPI+"/unload", M{})
		mediaCall(t, s, "GET", styleAPI+"/"+str(run, "id")+"/input.mp4", nil, 404)
	}
}

func TestMediaDownloadPlanAndLoad(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	dir := t.TempDir()
	t.Setenv("BQTRAIN_MEDIA_BIN", dir)
	if err := os.WriteFile(join(dir, "sd-cli"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := testService(t)
	const repo = "Example/SDXL-Media"
	const rev = "1234567890abcdef"
	const fileName = "model.gguf"
	const data = "GGUF0123456789abcdefghijklmnop"
	var downloaded atomic.Int32
	hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models/" + repo:
			json.NewEncoder(w).
				Encode(manifest{SHA: rev, Siblings: []file{sampleFile(fileName, data), sampleFile("unselected.bin", "x")}})
		case "/" + repo + "/resolve/" + rev + "/" + fileName:
			downloaded.Add(1)
			w.Write([]byte(data))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer hub.Close()
	for key, value := range map[string]string{"hub_source": "huggingface", "hub_hf_endpoint": hub.URL, "bq_fallback_endpoint": "http://127.0.0.1:1"} {
		if err := s.set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	params := M{"model_path": repo, "gguf_filename": fileName}
	plan := mediaResponse(t, s, "POST", imageAPI+"download-plan", params)
	if plan["revision"] != rev || num(plan, "total_bytes") != len(data) || downloaded.Load() != 0 {
		t.Fatal(plan)
	}
	mediaCall(t, s, "POST", imageAPI+"load", params, 400)
	params["download"], params["revision"], params["hub_source"] = true, rev, "huggingface"
	params["download_files"] = []string{"unexpected.gguf"}
	mediaCall(t, s, "POST", imageAPI+"load", params, 400)
	if downloaded.Load() != 0 {
		t.Fatal("fetched before confirmation")
	}
	params["download_files"] = obj(list(plan["entries"])[0])["files"]
	ready := mediaResponse(t, s, "POST", imageAPI+"load", params)
	if ready["loaded"] != true || downloaded.Load() != 1 ||
		s.selectedMedia("image").path != s.cachedMedia(repo, fileName) {
		t.Fatal(ready)
	}
	if plan = mediaResponse(t, s, "POST", imageAPI+"download-plan", params); num(plan, "total_bytes") != 0 {
		t.Fatal(plan)
	}
}

func TestMediaGridStop(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires POSIX executable fixture")
	}
	s := testService(t)
	dir := t.TempDir()
	t.Setenv("BQTRAIN_MEDIA_BIN", dir)
	for key, b := range map[string][]byte{
		"sd-cli": []byte(`#!/bin/sh
d=$(dirname "$0")
touch "$d/started"
until test -f "$d/finish"; do sleep .02; done
while test "$1" != "--output"; do test "$#" -gt 1 || exit 1; shift; done
cp "$d/fixture.png" "$2"
`), "fixture.png": mediaFixture(t), "picture.gguf": []byte("GGUFpayload"),
	} {
		if err := os.WriteFile(join(dir, key), b, 0700); err != nil {
			t.Fatal(err)
		}
	}
	mediaResponse(t, s, "POST", imageAPI+"load", M{"model_path": join(dir, "picture.gguf")})
	for i := range 2 {
		id := "test-" + fmt.Sprint(i)
		args := M{"prompt": "ok", "cancel_id": id}
		if i == 0 {
			args["batch_size"] = 5
		} else {
			args["xy"] = M{"x": M{"field": "seed", "values": []int{1, 2, 3}}}
		}
		mediaResponse(t, s, "POST", imageAPI+"queue", args)
		deadline := time.Now().Add(time.Second * 6)
		for {
			if _, e := os.Stat(join(dir, "started")); e == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("fixture not started")
			}
			time.Sleep(time.Millisecond * 20)
		}
		if v := mediaResponse(t, s, "POST", imageAPI+"generate/end-sequence", M{"cancel_id": "other"}); v["ending"] != false {
			t.Fatal(v)
		}
		if v := mediaResponse(t, s, "POST", imageAPI+"generate/end-sequence", M{"cancel_id": id}); v["ending"] != true {
			t.Fatal(v)
		}
		if e := os.WriteFile(join(dir, "finish"), nil, 0600); e != nil {
			t.Fatal(e)
		}
		for {
			job := mediaResponse(t, s, "GET", imageAPI+"generate-progress?cancel_id="+id, nil)
			if job["active"] != true {
				if job["status"] != "completed" || len(list(job["image_ids"])) != 1 {
					t.Fatal(job)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatal(job)
			}
			time.Sleep(time.Millisecond * 20)
		}
		_ = os.Remove(join(dir, "started"))
		_ = os.Remove(join(dir, "finish"))
	}
}
