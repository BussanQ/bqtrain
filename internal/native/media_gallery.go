package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func mediaPage(r *http.Request) (int, int, error) {
	q := r.URL.Query()
	limit, offset := 24, 0
	var err error
	if q.Has("limit") {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err == nil && q.Has("offset") {
		offset, err = strconv.Atoi(q.Get("offset"))
	}
	if err != nil || limit < 1 || limit > 250 || offset < 0 {
		return 0, 0, errors.New("无效的媒体分页")
	}
	return limit, offset, nil
}

func mediaName(name, fallback string) string {
	name = filepath.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 127 {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || name == ".." || name == "/" {
		return fallback
	}
	r := []rune(name)
	return string(r[:min(len(r), 255)])
}

func serveMedia(w http.ResponseWriter, r *http.Request, name, contentType string, file io.ReadSeeker) (any, error) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, file)
	return nil, sent
}

func (s *Service) mediaCollection(w http.ResponseWriter, r *http.Request, kind, path string, m M) (any, error) {
	id, action, _ := strings.Cut(path, "/")
	if kind == "audio" && id == "group" {
		return s.audioGroup(w, r, action)
	}
	if kind == "audio" && action == "source/file" && (r.Method == "GET" || r.Method == "HEAD") {
		return s.audioSource(w, r, id)
	}
	if path == "" {
		switch r.Method {
		case "POST":
			if kind == "voice" {
				return s.saveVoice(r.Context(), m)
			}
			if kind == "input" {
				return s.importMedia(r, kind)
			}
		case "GET":
			q := r.URL.Query()
			limit, offset, err := mediaPage(r)
			if err != nil {
				return nil, err
			}
			if kind == "voice" && !q.Has("limit") {
				limit = 250
			}
			items, more, err := s.listMedia(kind, q.Get("archived") == "true", limit, offset, q.Get("before"))
			if err != nil {
				return nil, err
			}
			field := map[string]string{"audio": "audio", "video": "videos", "image": "images", "voice": "voices", "transcript": "transcripts", "input": "inputs"}[kind]
			out := M{field: items, "has_more": more}
			if more && len(items) > 0 {
				last := items[len(items)-1]
				cursor := str(last, "id")
				if kind == "transcript" {
					cursor = str(last, "created_at") + "|" + cursor
				}
				out["next_cursor"] = cursor
			}
			return out, nil
		}
		return nil, errMediaRoute
	}
	if kind == "input" && path == "trim" && r.Method == "POST" {
		return s.trimMedia(r.Context(), m)
	}
	if path == "import" && r.Method == "POST" && (kind == "image" || kind == "video" || kind == "audio") {
		return s.importMedia(r, kind)
	}
	if action == "transcribe" && r.Method == "POST" && (kind == "input" || kind == "voice" || kind == "audio") {
		engine := s.selectedMedia("stt")
		if engine.id == "" {
			return nil, errors.New("请先在音频工作区选用本机转写模型")
		}
		ctx, stop, e := s.mediaTask(r.Context(), "", "")
		if e != nil {
			return nil, e
		}
		defer stop()
		field := map[string]string{"input": "input_id", "audio": "clip_id", "voice": "voice_id"}[kind]
		wave, _, e := s.soundSource(M{field: id})
		if e != nil {
			return nil, e
		}
		return s.recognize(
			ctx,
			wave,
			M{"engine": engine.family, "model": engine.id, "load_id": engine.token, "language": str(m, "language")},
			nil,
		)
	}
	if action == "" {
		switch r.Method {
		case "GET":
			return s.mediaRecord(kind, id)
		case "DELETE":
			if kind == "image" || kind == "video" || kind == "audio" {
				// Gallery and library share an original. Delete the library overlay
				// (favorite, folder and display name) in the same path as its UI.
				s.workspace.library.Lock()
				defer s.workspace.library.Unlock()
				if !s.owner() {
					return nil, noAccess
				}
				_, err := s.deleteLibraryItem(M{"id": kind + ":" + id}, nil)
				return M{"deleted": true}, err
			}
			return M{"deleted": true}, s.deleteMedia(kind, id)
		case "PATCH":
			return s.updateMedia(kind, id, m)
		}
	}
	if kind == "transcript" {
		return nil, errMediaRoute
	}
	f, meta, err := s.openMedia(kind, id)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	a := mediaAreas[kind]
	if action == "file" && (r.Method == "GET" || r.Method == "HEAD") {
		if thumb := r.URL.Query().Get("thumb"); kind == "image" && thumb != "" {
			size, err := strconv.Atoi(thumb)
			if err != nil || size < 1 || size > 2048 {
				return nil, errors.New("缩略图尺寸无效")
			}
			b, err := mediaThumb(f, size)
			if err != nil {
				return nil, err
			}
			return serveMedia(w, r, id+".jpg", "image/jpeg", bytes.NewReader(b))
		}
		return serveMedia(w, r, id+a.ext, a.mime, f)
	}
	if action == "project" && r.Method == "POST" && a.subdir == "" {
		return s.copyToProject(str(m, "project_id"), a.location, id+a.ext, f)
	}
	if kind == "video" {
		return s.mediaVideoTool(w, r, action, f, meta, m)
	}
	return nil, errMediaRoute
}

func (s *Service) importMedia(r *http.Request, kind string) (M, error) {
	ctx, done, err := s.mediaTask(r.Context(), "", "")
	if err != nil {
		return nil, err
	}
	defer done()
	name := mediaName(r.URL.Query().Get("name"), "本地文件")
	base := M{"prompt": name, "model": "本地导入", "workflow": "import", "steps": nil, "guidance": nil, "seed": nil}
	switch kind {
	case "audio", "input":
		b, err := mediaRead(r.Body, mediaSoundMax)
		if err != nil {
			return nil, err
		}
		wav, err := decodeMediaSound(ctx, b)
		if err != nil {
			return nil, err
		}
		if kind == "input" {
			return s.saveAudioInput(ctx, name, wav)
		}
		maps.Copy(base, wav.meta())
		base["audio_type"] = "import"
		return s.saveMedia(ctx, kind, base, bytes.NewReader(wav.bytes()))
	case "image":
		raw, err := mediaRead(r.Body, mediaPictureMax)
		if err != nil {
			return nil, err
		}
		img, err := decodeMediaImage(raw)
		if err != nil {
			return nil, err
		}
		png, err := encodeMediaPNG(img)
		if err != nil {
			return nil, err
		}
		base["width"], base["height"] = img.Bounds().Dx(), img.Bounds().Dy()
		return s.saveMedia(ctx, kind, base, bytes.NewReader(png))
	case "video":
		dir, err := os.MkdirTemp("", "bq-video-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		src, err := mediaTemp(dir, "source", r.Body, mediaVideoMax)
		if err != nil {
			return nil, err
		}
		if mediaBinary("ffmpeg") == "" || mediaBinary("ffprobe") == "" {
			dst := filepath.Join(dir, "input.mp4")
			info, e := s.videoCodec(ctx, src, dst, "mp4", nil)
			if e != nil {
				return nil, e
			}
			return s.saveEncodedVideo(ctx, base, info, dst)
		}
		if _, err = probeMediaVideo(ctx, dir, src); err != nil {
			return nil, err
		}
		dst := filepath.Join(dir, "input.mp4")
		if err = ffmpegMedia(ctx, dir, src, "-map", "0:v:0", "-map", "0:a:0?", "-c:v", "libx264", "-vf", "scale=trunc(iw/2)*2:trunc(ih/2)*2", "-pix_fmt", "yuv420p", "-c:a", "aac", "-movflags", "+faststart", "-fs", strconv.Itoa(mediaVideoMax+65536), dst); err != nil {
			return nil, err
		}
		return s.saveMediaVideo(ctx, base, dir, dst)
	}
	return nil, errMediaRoute
}

func (s *Service) saveMediaVideo(ctx context.Context, meta M, dir, path string) (M, error) {
	if mediaBinary("ffprobe") == "" {
		info, e := s.videoCodec(ctx, path, "", "probe", nil)
		if e != nil {
			return nil, e
		}
		return s.saveEncodedVideo(ctx, meta, info, path)
	}
	raw, err := probeMediaVideo(ctx, dir, path)
	if err != nil {
		return nil, err
	}
	maps.Copy(meta, raw)
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return s.saveMedia(ctx, "video", meta, f)
}

func (s *Service) mediaVideoTool(
	w http.ResponseWriter,
	r *http.Request,
	action string,
	src io.Reader,
	meta, m M,
) (any, error) {
	q := r.URL.Query()
	if !((action == "frame" || action == "export") && r.Method == "GET" || action == "audio-input" && r.Method == "POST") {
		return nil, errMediaRoute
	}
	ctx, done, err := s.mediaTask(r.Context(), "", "")
	if err != nil {
		return nil, err
	}
	defer done()
	dir, err := os.MkdirTemp("", "bq-clip-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	input, err := mediaTemp(dir, "source.mp4", src, mediaVideoMax)
	if err != nil {
		return nil, err
	}
	duration := mediaFloat(meta, "duration_s", 0)
	args := []string{}
	ext, mime := "", ""
	options := M{}
	switch action {
	case "frame":
		t, err := strconv.ParseFloat(q.Get("at"), 64)
		if err != nil || math.IsNaN(t) || t < 0 || t > duration {
			return nil, errors.New("请选择视频范围内的帧时间")
		}
		t = min(t, max(0, duration-1/max(1, mediaFloat(meta, "fps", 30))))
		options["start"] = t
		ext, mime = ".png", "image/png"
		args = []string{"-ss", fmt.Sprintf("%.6f", t), "-frames:v", "1", "-an"}
		if q.Has("max_px") {
			size, e := strconv.Atoi(q.Get("max_px"))
			if e != nil || size < 1 || size > 2048 {
				return nil, errors.New("预览尺寸无效")
			}
			options["max_px"] = size
			args = append(
				args,
				"-vf",
				fmt.Sprintf("scale=w='min(%d,iw)':h='min(%d,ih)':force_original_aspect_ratio=decrease", size, size),
			)
		}
	case "audio-input":
		start, end := mediaFloat(m, "start_s", 0), mediaFloat(m, "end_s", duration)
		if start < 0 || end <= start || end > duration+0.001 {
			return nil, errors.New("音频截取范围无效")
		}
		options["start"], options["end"] = start, end
		ext, mime = ".wav", "audio/wav"
		args = []string{
			"-ss",
			fmt.Sprintf("%.6f", start),
			"-t",
			fmt.Sprintf("%.6f", end-start),
			"-map",
			"0:a:0",
			"-vn",
			"-acodec",
			"pcm_s16le",
			"-ac",
			"1",
			"-ar",
			"24000",
			"-fs",
			strconv.Itoa(mediaSoundMax + 65536),
		}
	case "export":
		switch q.Get("format") {
		case "gif":
			ext, mime = ".gif", "image/gif"
			args = []string{"-vf", "fps=12,scale='min(640,iw)':-1:flags=lanczos", "-loop", "0", "-an"}
		case "webm":
			ext, mime = ".webm", "video/webm"
			args = []string{
				"-c:v",
				"libvpx-vp9",
				"-deadline",
				"good",
				"-cpu-used",
				"4",
				"-crf",
				"32",
				"-b:v",
				"0",
				"-c:a",
				"libopus",
			}
		default:
			return nil, errors.New("可导出 GIF 或 WebM")
		}
		args = append(args, "-fs", strconv.Itoa(mediaVideoMax+65536))
	}
	dst := filepath.Join(dir, "clip"+ext)
	if mediaBinary("ffmpeg") == "" {
		op := action
		if op == "export" {
			op = q.Get("format")
		}
		_, err = s.videoCodec(ctx, input, dst, op, options)
	} else {
		err = ffmpegMedia(ctx, dir, input, append(args, dst)...)
	}
	if err != nil {
		return nil, err
	}
	if action == "audio-input" {
		data, err := readMediaOutput(dst, mediaSoundMax)
		if err != nil {
			return nil, err
		}
		wav, err := readMediaWave(data)
		if err != nil {
			return nil, err
		}
		return s.saveAudioInput(ctx, "视频音频.wav", wav)
	}
	out, err := os.Open(dst)
	if err != nil {
		return nil, err
	}
	defer out.Close()
	if st, e := out.Stat(); e != nil || st.Size() == 0 || st.Size() > mediaVideoMax {
		return nil, errMediaSize
	}
	return serveMedia(w, r, "clip"+ext, mime, out)
}

func (s *Service) saveAudioInput(ctx context.Context, name string, wav mediaWave) (M, error) {
	data := wav.bytes()
	metadata := wav.meta()
	metadata["name"], metadata["kind"] = name, "input"
	metadata["sha256"] = fmt.Sprintf("%x", sha256.Sum256(data))
	metadata["created_at_epoch"] = time.Now().Unix()
	return s.saveMedia(ctx, "input", metadata, bytes.NewReader(data))
}

func (s *Service) soundSource(ref M) (mediaWave, M, error) {
	var src string
	var id string
	for field, kind := range map[string]string{"voice_id": "voice", "clip_id": "audio", "input_id": "input"} {
		if str(ref, field) != "" {
			if id != "" {
				return mediaWave{}, nil, errors.New("请选择一个音频来源")
			}
			src, id = kind, str(ref, field)
		}
	}
	if id == "" {
		return mediaWave{}, nil, errors.New("缺少音频来源")
	}
	f, meta, err := s.openMedia(src, id)
	if err != nil {
		return mediaWave{}, nil, err
	}
	defer f.Close()
	raw, err := mediaRead(f, mediaSoundMax)
	if err != nil {
		return mediaWave{}, nil, err
	}
	wav, err := readMediaWave(raw)
	if src == "audio" {
		src = "clip"
	}
	name := str(meta, "name")
	if name == "" {
		name = str(meta, "prompt")
	}
	return wav, M{"kind": src, "id": id, "name": mediaName(name, id+".wav")}, err
}

func (s *Service) saveVoice(ctx context.Context, m M) (M, error) {
	wav, _, err := s.soundSource(obj(m["source"]))
	if err != nil {
		return nil, err
	}
	if wav.duration() > 30 {
		return nil, errors.New("音色样本最长 30 秒，请先裁剪音频")
	}
	sample := wav.mono(24000, 30*24000)
	meta := sample.meta()
	meta["created_at_epoch"] = time.Now().Unix()
	if err = voiceFields(meta, m); err != nil {
		return nil, err
	}
	return s.saveMedia(ctx, "voice", meta, bytes.NewReader(sample.bytes()))
}

func (s *Service) trimMedia(ctx context.Context, m M) (M, error) {
	wav, meta, err := s.soundSource(obj(m["source"]))
	if err != nil {
		return nil, err
	}
	start, end := mediaFloat(m, "start_s", -1), mediaFloat(m, "end_s", -1)
	if !(start >= 0 && end > start && end <= wav.duration()+0.001) {
		return nil, errors.New("请选择音频内的有效时间段")
	}
	frame := wav.channels * 2
	first := int(math.Round(start*float64(wav.rate))) * frame
	last := min(len(wav.pcm), int(math.Round(end*float64(wav.rate)))*frame)
	if first >= last {
		return nil, errors.New("选定的音频过短")
	}
	wav.pcm = wav.pcm[first:last]
	if err = wav.adjustLevels(ctx, m); err != nil {
		return nil, err
	}
	return s.saveAudioInput(ctx, "片段-"+str(meta, "name"), wav)
}
