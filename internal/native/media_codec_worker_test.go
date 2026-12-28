package native

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestPyAVGallery(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("needs an isolated compute environment with PyAV")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_MEDIA_BIN", "")
	s := testService(t)
	path := join(t.TempDir(), "clip.mp4")
	worker, e := filepath.Abs("worker")
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(t.Context(), s.TrainingPython(), "-IB", "-c", `
import sys
sys.path.insert(0,sys.argv[1])
from video_io import write_video,read_audio,continuation,probe
from PIL import Image
import numpy as np
path=sys.argv[2]
a=np.zeros((1,2,24000),np.float32)
a[:,:,2400:4100]=.2
a[:,:,12000:14800]=-.2
frames=[Image.new("RGB",(96,64),(i*9,0,200)) for i in range(24)]
write_video(path,frames,24,a,24000)
m=probe(path)
assert m["fps"]==24 and m["num_frames"]==24 and m["has_audio"],m
assert abs(read_audio(path,24000,.08,.35)).max()>.1
for keep,red in [("first",0),("last",171)]:
 c={"width":64,"height":64,"fps":24,"continuation_keep":keep,"continuation_video":path}
 f=continuation(c)
 assert len(f)==5 and f[0].size==(64,64)
 assert abs(f[0].getpixel((0,0))[0]-red)<6
`, worker, path)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	if mediaBinary("ffprobe") != "" && mediaBinary("ffmpeg") != "" {
		t.Log("system FFmpeg installed, exercising PyAV directly")
		if _, e := s.videoCodec(t.Context(), path, join(t.TempDir(), "out.mp4"), "mp4", nil); e != nil {
			t.Fatal(e)
		}
	}
	record := mediaResponse(t, s, "POST", videoAPI+"gallery/import?name=clip", raw)
	if num(record, "width") != 96 || num(record, "num_frames") != 24 || num(record, "fps") != 24 {
		t.Fatal(record)
	}
	root := videoAPI + "gallery/" + str(record, "id")
	for suffix, mime := range map[string]string{"/frame?at=0.5&max_px=48": "image/png", "/export?format=gif": "image/gif", "/export?format=webm": "video/webm"} {
		rec := mediaCall(t, s, "GET", root+suffix, nil, 200)
		b := rec.Body.Bytes()
		if rec.Header().Get("Content-Type") != mime || len(b) < 32 {
			t.Fatal(suffix)
		}
		switch mime {
		case "image/png":
			frame, e := decodeMediaImage(b)
			if e != nil || frame.Bounds().Dx() != 48 || frame.Bounds().Dy() != 32 {
				t.Fatal(e)
			}
			red, _, _, _ := frame.At(22, 16).RGBA()
			if red>>8 < 93 || red>>8 > 122 {
				t.Fatal("wrong frame", red>>8)
			}
		case "image/gif":
			if !bytes.HasPrefix(b, []byte("GIF8")) {
				t.Fatal("GIF")
			}
		case "video/webm":
			if !validClip(bytes.NewReader(b), "out.webm") {
				t.Fatal("WebM")
			}
		}
	}
	clip := mediaResponse(t, s, "POST", root+"/audio-input", M{"start_s": .1, "end_s": .3})
	if num(clip, "sample_rate") != 24000 || mediaFloat(clip, "duration_s", 0) < .19 {
		t.Fatal(clip)
	}
	mediaCall(t, s, "POST", videoAPI+"gallery/import?name=clip.mp4", []byte("#EXTM3U\n#EXTINF:1\ninvalid"), 400)
}

func TestPyAVRestyle(t *testing.T) {
	if os.Getenv("BQTRAIN_TORCH_TEST") != "1" {
		t.Skip("requires a local PyAV environment")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("BQTRAIN_MEDIA_BIN", "")
	s := testService(t)
	if env := mediaResponse(t, s, "GET", styleAPI+"/status", nil); env["available"] != true || env["local"] != true ||
		env["local_weights"] != false {
		t.Fatal(env)
	}
	data, header := multipartRestyle(t, nil, 7, M{"filter": "ink"})
	started := mediaResponse(t, s, "POST", styleAPI, data, "Content-Type", header)
	deadline := time.Now().Add(time.Minute)
	for {
		job := mediaResponse(t, s, "GET", styleAPI+"/progress", nil)
		if job["active"] != true {
			if job["phase"] != "done" || num(obj(job["video"]), "num_frames") != 5 {
				t.Fatal(job)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(job)
		}
		time.Sleep(30 * time.Millisecond)
	}
	for _, k := range []string{"input", "control", "output"} {
		b := mediaCall(t, s, "GET", styleAPI+"/"+str(started, "id")+"/"+k+".mp4", nil, 200).Body.Bytes()
		if !validClip(bytes.NewReader(b), k+".mp4") {
			t.Fatal(k)
		}
		if k == "input" {
			upload, header := multipartRestyle(t, b, 0, nil)
			preview := mediaResponse(t, s, "POST", styleAPI+"/preview", upload, "Content-Type", header)
			if num(preview, "frames") != 5 {
				t.Fatal("roundtrip", num(preview, "frames"))
			}
		}
	}
	mediaResponse(t, s, "POST", styleAPI+"/unload", M{})
	if job := mediaResponse(t, s, "GET", styleAPI+"/progress", nil); job["id"] != nil {
		t.Fatal(job)
	}
}
