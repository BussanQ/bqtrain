package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/image/draw"
)

const (
	restyleWidth  = 832
	restyleHeight = 480
	restyleFPS    = 30
	restyleMax    = 121
)

type restyleJob struct {
	status         M
	cancel         func()
	input, control []byte
}
type restyleSource struct {
	service    *Service
	pipeline   mediaModel
	dir, video string
	files      []string
	seconds    float64
	params     M
}

func (s *Service) mediaRestyle(w http.ResponseWriter, r *http.Request, tail string) (any, error) {
	h := &s.media
	if r.Method == "GET" || r.Method == "HEAD" {
		if tail == "status" {
			status := M{"available": true, "setup": M{"active": false}}
			if !s.canEncodeRestyle() {
				status["available"], status["reason"] = false, "请配置含 PyAV 的计算环境或 FFmpeg 和 ffprobe。图像序列仍可预览。"
			}
			s.restyleStatus(r, status)
			return status, nil
		}
		h.mu.Lock()
		task := h.restyle
		h.mu.Unlock()
		if tail == "progress" {
			if task.status == nil {
				return M{"active": false}, nil
			}
			return task.status, nil
		}
		id, name, _ := strings.Cut(tail, "/")
		if task.status["id"] != id || task.status["phase"] != "done" {
			return nil, errMediaMissing
		}
		switch name {
		case "input.mp4":
			return serveMedia(w, r, name, "video/mp4", bytes.NewReader(task.input))
		case "control.mp4":
			return serveMedia(w, r, name, "video/mp4", bytes.NewReader(task.control))
		case "output.mp4":
			f, _, err := s.openMedia("video", str(obj(task.status["video"]), "id"))
			if err != nil {
				return nil, err
			}
			defer f.Close()
			return serveMedia(w, r, name, "video/mp4", f)
		}
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	switch tail {
	case "cancel", "unload":
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.restyle.cancel != nil {
			if tail == "unload" {
				return nil, errors.New("请先取消当前任务")
			}
			h.restyle.cancel()
			return M{"cancelled": true}, nil
		}
		if tail == "unload" {
			h.restyle = restyleJob{}
		}
		return M{"cancelled": false}, nil
	case "", "preview":
	default:
		return nil, errMediaRoute
	}
	dir, err := os.MkdirTemp("", "bq-restyle-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if dir != "" {
			os.RemoveAll(dir)
		}
	}()
	src := &restyleSource{dir: dir, params: M{}, service: s}
	if err = src.read(w, r); err != nil {
		return nil, err
	}
	if tail == "preview" {
		ctx, done, err := s.mediaTask(r.Context(), "", "")
		if err != nil {
			return nil, err
		}
		defer done()
		return src.preview(ctx)
	}
	if !s.canEncodeRestyle() {
		return nil, errors.New("请先配置含 PyAV 的计算环境或 FFmpeg 和 ffprobe")
	}
	id := randomID()
	provider := str(src.params, "provider_id")
	ctx, done, err := s.mediaTask(s.ctx, "restyle-"+id, provider)
	if err != nil {
		return nil, err
	}
	var c *connection
	status := M{"id": id, "active": true, "phase": "decode"}
	if provider != "" {
		c, err = s.mediaProvider(provider, "Cosmos3 Nano")
		if err != nil {
			done()
			return nil, err
		}
		if !c.mediaLoopback() {
			done()
			return nil, errors.New("风格迁移需要本机 sd-server 的回环地址")
		}
	} else if src.params["filter"] == "diffusers" {
		src.pipeline, err = s.readyTransfer(r)
		if err != nil {
			done()
			return nil, err
		}
	}
	if c != nil || src.pipeline.id != "" {
		prompt := str(src.params, "prompt")
		if prompt == "" || strings.Contains(strings.ToLower(prompt), "<lora:") {
			done()
			return nil, errors.New("请输入有效的画面描述")
		}
		seed := rand.IntN(2147483647)
		if v := str(src.params, "seed"); v != "" {
			seed, err = strconv.Atoi(v)
			if err != nil || seed < 0 || seed > 2147483647 {
				done()
				return nil, errors.New("无效的随机种子")
			}
		}
		status["seed"] = seed
	} else if src.params["filter"] != "ink" {
		done()
		return nil, errors.New("请选择本机线稿、Diffusers 或 sd-server")
	}
	ctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	if h.restyle.cancel != nil {
		h.mu.Unlock()
		cancel()
		done()
		return nil, errors.New("已有风格迁移任务正在执行")
	}
	h.restyle = restyleJob{status: status, cancel: cancel}
	h.mu.Unlock()
	dir = "" // Ownership passes to the worker, including on cancellation.
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer done()
		defer cancel()
		defer os.RemoveAll(src.dir)
		update := func(fields M) {
			h.mu.Lock()
			next := maps.Clone(h.restyle.status)
			maps.Copy(next, fields)
			h.restyle.status = next
			h.mu.Unlock()
		}
		task, err := s.processRestyle(ctx, src, c, status, update)
		h.mu.Lock()
		defer h.mu.Unlock()
		task.status = maps.Clone(h.restyle.status)
		task.status["active"] = false
		if err == nil {
			task.status["phase"] = "done"
		} else if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			task.status["phase"] = "cancelled"
		} else {
			task.status["phase"], task.status["error"] = "error", err.Error()
		}
		h.restyle = task
	}()
	return status, nil
}

// Consume each upload into a private file before acknowledging an asynchronous
// job. Client-supplied names are used for sorting only.
func (src *restyleSource) read(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, mediaVideoMax+(1<<20))
	parts, err := r.MultipartReader()
	if err != nil {
		return errors.New("请选择视频或连续图像")
	}
	type entry struct{ name, path string }
	var frames []entry
	var size int64
	for {
		part, err := parts.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("读取视频或图像序列失败")
		}
		key := part.FormName()
		switch key {
		case "video", "frames":
			if src.video != "" || len(frames) >= restyleMax || key == "video" && len(frames) != 0 ||
				part.FileName() == "" {
				return errors.New("请选择单个视频或 5 至 121 张连续图像")
			}
			limit := int64(mediaVideoMax)
			if key == "frames" {
				limit = mediaPictureMax
			}
			path, err := mediaTemp(src.dir, randomID(), part, min(limit, mediaVideoMax-size))
			if err != nil {
				return err
			}
			info, err := os.Stat(path)
			if err != nil {
				return err
			}
			size += info.Size()
			if key == "video" {
				src.video = path
			} else {
				f, e := os.Open(path)
				if e != nil {
					return e
				}
				cfg, _, e := image.DecodeConfig(f)
				f.Close()
				if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 16384 || cfg.Height > 16384 || int64(cfg.Width)*int64(cfg.Height) > 40_000_000 {
					return errors.New("序列中存在无效或过大的图像")
				}
				frames = append(frames, entry{part.FileName(), path})
			}
		case "prompt", "seed", "provider_id", "filter":
			value, e := io.ReadAll(io.LimitReader(part, 65537))
			if e != nil || len(value) > 65536 {
				return errors.New("风格参数过长")
			}
			src.params[key] = strings.TrimSpace(string(value))
		default:
			return errors.New("不支持的媒体字段")
		}
	}
	if src.video != "" {
		return nil
	}
	if len(frames) < 5 {
		return errors.New("至少需要 5 帧")
	}
	slices.SortStableFunc(frames, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	for _, v := range frames {
		src.files = append(src.files, v.path)
	}
	src.seconds = float64(len(frames)) / restyleFPS
	return nil
}

func (src *restyleSource) decode(ctx context.Context) error {
	if src.video != "" {
		if src.service != nil && (mediaBinary("ffprobe") == "" || mediaBinary("ffmpeg") == "") {
			meta, e := src.service.videoCodec(ctx, src.video, src.dir, "restyle-input", nil)
			if e != nil {
				return e
			}
			src.seconds = mediaFloat(meta, "duration_s", 0)
		} else {
			meta, err := probeMediaVideo(ctx, src.dir, src.video)
			if err != nil {
				return err
			}
			src.seconds = mediaFloat(meta, "duration_s", 0)
			filter := fmt.Sprintf("fps=%d,scale=%d:%d:force_original_aspect_ratio=increase,crop=%d:%d", restyleFPS, restyleWidth, restyleHeight, restyleWidth, restyleHeight)
			if err = ffmpegMedia(ctx, src.dir, src.video, "-an", "-vf", filter, "-frames:v", strconv.Itoa(restyleMax), join(src.dir, "v-%04d.png")); err != nil {
				return err
			}
		}
		names, err := os.ReadDir(src.dir)
		if err != nil {
			return err
		}
		for _, name := range names {
			if strings.HasPrefix(name.Name(), "v-") {
				src.files = append(src.files, join(src.dir, name.Name()))
			}
		}
	}
	if len(src.files) < 5 {
		return errors.New("至少需要 5 帧")
	}
	src.files = src.files[:(len(src.files)-1)/4*4+1]
	return nil
}

// Crop centrally before resizing. Sobel edges retain shape and motion without
// sending the original pixels to a generative server.
func restyleFrame(path string) (*image.RGBA, *image.Gray, error) {
	raw, err := readMediaOutput(path, mediaPictureMax)
	if err != nil {
		return nil, nil, err
	}
	src, err := decodeMediaImage(raw)
	if err != nil {
		return nil, nil, err
	}
	box := src.Bounds()
	w, h := box.Dx(), box.Dy()
	if w*restyleHeight > h*restyleWidth {
		cut := (w - h*restyleWidth/restyleHeight) / 2
		box.Min.X += cut
		box.Max.X -= cut
	} else {
		cut := (h - w*restyleHeight/restyleWidth) / 2
		box.Min.Y += cut
		box.Max.Y -= cut
	}
	bounds := image.Rect(0, 0, restyleWidth, restyleHeight)
	frame := image.NewRGBA(bounds)
	draw.ApproxBiLinear.Scale(frame, bounds, src, box, draw.Src, nil)
	gray := image.NewGray(bounds)
	draw.Draw(gray, bounds, frame, image.Point{}, draw.Src)
	edges := image.NewGray(bounds)
	abs := func(v int) int { return max(v, -v) }
	for y := 1; y < restyleHeight-1; y++ {
		for x := 1; x < restyleWidth-1; x++ {
			i := y*restyleWidth + x
			p := gray.Pix
			a, b := i-restyleWidth, i+restyleWidth
			gx := int(p[a+1]) + 2*int(p[i+1]) + int(p[b+1]) - int(p[a-1]) - 2*int(p[i-1]) - int(p[b-1])
			gy := int(p[b+1]) + 2*int(p[b]) + int(p[b-1]) - int(p[a+1]) - 2*int(p[a]) - int(p[a-1])
			edges.Pix[i] = byte(min(255, max(0, abs(gx)+abs(gy)-48)))
		}
	}
	return frame, edges, nil
}
func (src *restyleSource) preview(ctx context.Context) (M, error) {
	if err := src.decode(ctx); err != nil {
		return nil, err
	}
	n := len(src.files)
	frame, edges, err := restyleFrame(src.files[n/2])
	if err != nil {
		return nil, err
	}
	out := M{
		"width":          restyleWidth,
		"height":         restyleHeight,
		"frames":         n,
		"seconds":        float64(n) / restyleFPS,
		"source_seconds": src.seconds,
	}
	for key, im := range map[string]image.Image{"frame_jpeg": frame, "edges_jpeg": edges} {
		var b bytes.Buffer
		if err = jpeg.Encode(&b, im, &jpeg.Options{Quality: 88}); err != nil {
			return nil, err
		}
		out[key] = base64.StdEncoding.EncodeToString(b.Bytes())
	}
	return out, nil
}

func (s *Service) processRestyle(
	ctx context.Context,
	src *restyleSource,
	c *connection,
	status M,
	update func(M),
) (restyleJob, error) {
	var empty restyleJob
	if err := src.decode(ctx); err != nil {
		return empty, err
	}
	n := len(src.files)
	controls := make([]string, 0, n)
	for i, path := range src.files {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		update(M{"phase": "edges", "step": i, "total": n, "num_frames": n})
		frame, edges, err := restyleFrame(path)
		if err != nil {
			return empty, err
		}
		for key, im := range map[string]image.Image{"input": frame, "control": edges} {
			png, err := encodeMediaPNG(im)
			if err != nil {
				return empty, err
			}
			if err = os.WriteFile(join(src.dir, fmt.Sprintf("%s-%04d.png", key, i+1)), png, 0600); err != nil {
				return empty, err
			}
			if key == "control" && c != nil {
				controls = append(controls, base64.StdEncoding.EncodeToString(png))
			}
		}
	}
	meta := M{
		"workflow": "restyle",
		"model":    "本机线稿",
		"engine":   "go",
		"prompt":   "黑白线稿",
		"seed":     nil,
		"steps":    nil,
		"guidance": nil,
	}
	update(M{"phase": "generate", "total": 0, "step": 0})
	if c != nil {
		meta["engine"], meta["model"], meta["prompt"], meta["seed"] = "sd-server", "Cosmos3 Nano", src.params["prompt"], status["seed"]
		request := M{
			"prompt":             meta["prompt"],
			"seed":               meta["seed"],
			"control_frames":     controls,
			"video_frames":       n,
			"fps":                restyleFPS,
			"width":              restyleWidth,
			"height":             restyleHeight,
			"output_format":      "avi",
			"output_compression": 90,
		}
		avi, err := c.restyle(ctx, request, src.dir)
		if err != nil {
			return empty, err
		}
		if mediaBinary("ffmpeg") != "" {
			_, err = mediaMP4(ctx, src.dir, avi)
		} else {
			_, err = s.videoCodec(ctx, avi, join(src.dir, "output.mp4"), "mp4", nil)
		}
		if err != nil {
			return empty, err
		}
	} else if src.pipeline.id != "" {
		meta["engine"], meta["model"], meta["prompt"], meta["seed"] = "diffusers", src.pipeline.id, src.params["prompt"], status["seed"]
		if err := s.renderTransfer(ctx, src, meta, update); err != nil {
			return empty, err
		}
	}
	update(M{"phase": "export"})
	var clips restyleJob
	for _, name := range []string{"input", "control", "output"} {
		if name == "output" && (c != nil || src.pipeline.id != "") {
			break
		}
		source, filter := name, "null"
		if name == "output" {
			source, filter = "control", "negate"
		}
		output := join(src.dir, name+".mp4")
		var err error
		if mediaBinary("ffmpeg") == "" {
			_, err = s.runWorker(
				ctx,
				"media-convert",
				M{
					"operation": "restyle-pack",
					"fps":       restyleFPS,
					"count":     n,
					"folder":    src.dir,
					"track":     source,
					"negative":  filter == "negate",
					"output":    output,
				},
				nil,
				nil,
			)
		} else {
			_, err = mediaExec(ctx, src.dir, "ffmpeg", nil, "-nostdin", "-v", "error", "-framerate", strconv.Itoa(restyleFPS), "-i", join(src.dir, source+"-%04d.png"), "-vf", filter, "-an", "-c:v", "libx264", "-threads", "2", "-pix_fmt", "yuv420p", "-movflags", "+faststart", output)
		}
		if err != nil {
			return empty, err
		}
		if name != "output" {
			clip, err := readMediaOutput(output, 48<<20)
			if err != nil {
				return empty, err
			}
			if name == "input" {
				clips.input = clip
			} else {
				clips.control = clip
			}
		}
	}
	record, err := s.saveMediaVideo(ctx, meta, src.dir, join(src.dir, "output.mp4"))
	if err != nil {
		return empty, err
	}
	update(M{"video": record})
	return clips, nil
}
func (c connection) restyle(ctx context.Context, m M, dir string) (string, error) {
	c.config = maps.Clone(c.config)
	base := strings.TrimSuffix(str(c.config, "base_url"), "/v1")
	c.config["base_url"] = strings.TrimSuffix(base, "/sdcpp")
	res, err := c.mediaDo(ctx, "/sdcpp/v1/vid_gen", "application/json", strings.NewReader(encode(m)))
	if err != nil {
		return "", err
	}
	job, err := c.mediaJSONResponse(res, 1<<20)
	if err != nil {
		return "", err
	}
	id := str(job, "id")
	if !mediaID.MatchString(id) {
		return "", badReply
	}
	path := "/sdcpp/v1/jobs/" + id
	defer func() {
		if ctx.Err() != nil {
			cancelCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if response, e := c.mediaDo(cancelCtx, path+"/cancel", "application/json", strings.NewReader("{}")); e == nil {
				response.Body.Close()
			}
		}
	}()
	for {
		res, err = c.mediaDo(ctx, path, "", nil)
		if err != nil {
			return "", err
		}
		job, err = c.mediaJSONResponse(res, 192<<20)
		if err != nil {
			return "", err
		}
		switch str(job, "status") {
		case "completed":
			result := obj(job["result"])
			if mediaURL := str(result, "media_url"); mediaURL != "" {
				if !strings.HasPrefix(mediaURL, path+"/") ||
					!mediaID.MatchString(strings.TrimPrefix(mediaURL, path+"/")) {
					return "", badReply
				}
				res, err = c.mediaDo(ctx, mediaURL, "", nil)
				if err != nil {
					return "", err
				}
				defer res.Body.Close()
				return mediaTemp(dir, "generated.avi", res.Body, mediaVideoMax)
			}
			b, err := mediaBase64(str(result, "b64_json"), mediaVideoMax)
			if err != nil {
				return "", err
			}
			return mediaTemp(dir, "generated.avi", bytes.NewReader(b), mediaVideoMax)
		case "cancelled", "canceled":
			return "", context.Canceled
		case "failed", "error":
			return "", errors.New("sd-server 生成失败，请确认已加载 Cosmos3 Nano 并支持控制帧")
		case "queued", "pending", "running", "processing", "in_progress":
		default:
			return "", badReply
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(1200 * time.Millisecond):
		}
	}
}
