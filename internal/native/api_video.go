package native

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// API videos have a short lifetime and a single credential owner. They
// are not published in the desktop gallery or in the workspace library.
type apiVideo struct {
	key                                  [32]byte
	id, model, repo, status, dir, file   string
	width, height, frames, fps, progress int
	created, finished                    time.Time
	cancel                               context.CancelFunc
}

func (v *apiVideo) response() M {
	out := M{
		"object":     "video",
		"id":         v.id,
		"model":      v.model,
		"status":     v.status,
		"created_at": v.created.Unix(),
		"progress":   v.progress,
		"seconds": strconv.Itoa(
			max(1, (v.frames+v.fps/2)/v.fps),
		),
		"size": strconv.Itoa(v.width) + "x" + strconv.Itoa(v.height),
	}
	if !v.finished.IsZero() {
		out["expires_at"] = v.finished.Add(time.Hour).Unix()
		if v.status == "completed" {
			out["completed_at"] = v.finished.Unix()
		} else {
			out["error"] = M{"code": "generation_error", "message": "Video generation failed"}
		}
	}
	return out
}
func (v *apiVideo) allowed(key [32]byte, g apiGrant) bool {
	return v != nil && v.key == key && g.allowsModel(v.model, v.repo)
}
func (h *visualAPIState) removeVideo(id string) {
	v := h.videos[id]
	delete(h.videos, id)
	v.cancel()
	if !v.finished.IsZero() && v.dir != "" {
		_ = os.RemoveAll(v.dir)
	}
}

func normalizeVideo(model mediaModel, m M) error {
	width, height, fps, frames := 832, 480, 16, 81
	first, cadence, limit := 1, 4, 257
	if model.exe == "diffusers" {
		family := renderFamily(model.family)
		if family.name == "" || !family.video() || family.cadence <= 0 {
			return errVisualInput
		}
		d := renderDefaults(family)
		dims := d["default_resolution"].([]int)
		width, height = dims[0], dims[1]
		fps, frames = num(d, "fps"), num(d, "num_frames")
		first, cadence, limit = family.first, family.cadence, num(d, "max_num_frames")
	}
	if m["width"] == nil {
		m["width"], m["height"] = width, height
	}
	if m["fps"] == nil {
		m["fps"] = fps
	}
	if secs := num(m, "seconds"); secs > 0 {
		frames = first + max(0, secs*num(m, "fps")-first+cadence/2)/cadence*cadence
	}
	if m["num_frames"] == nil {
		m["num_frames"] = frames
	}
	n := num(m, "num_frames")
	if num(m, "fps") <= 0 || n < first || n > limit || (n-first)%cadence != 0 || validateVisual("video", m) != nil {
		return errVisualInput
	}
	if model.exe == "diffusers" {
		return videoConditioning(model, m)
	}
	return nil
}

func (s *Service) createVideo(
	w http.ResponseWriter,
	key [32]byte,
	id string,
	model mediaModel,
	m M,
	release func(),
	g apiGrant,
) bool {
	if normalizeVideo(model, m) != nil {
		apiError(w, 400, "invalid_request", "Unsupported video duration, dimensions, or reference input")
		return false
	}
	h := &s.media.api
	ctx, cancel := context.WithCancel(s.ctx)
	_, repo := visualPublicID("video", model.id)
	v := &apiVideo{
		key:     key,
		id:      "video_" + randomID(),
		model:   id,
		repo:    repo,
		status:  "queued",
		created: time.Now(),
		cancel:  cancel,
		width:   num(m, "width"),
		height:  num(m, "height"),
		fps:     num(m, "fps"),
		frames:  num(m, "num_frames"),
	}
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		cancel()
		apiError(w, 503, "unavailable", "Service stopping")
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	h.mu.Lock()
	if !h.policy.serve || len(h.videos) >= 8 {
		h.mu.Unlock()
		cancel()
		s.wg.Done()
		apiError(w, 429, "busy", "Video storage is full or disabled. Delete completed jobs before submitting more.")
		return false
	}
	h.videos[v.id] = v
	state := v.response()
	h.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer cancel()
		defer release()
		s.runAPIVideo(ctx, g, v, model, m)
	}()
	respond(w, 200, state)
	return true
}
func (s *Service) runAPIVideo(ctx context.Context, g apiGrant, v *apiVideo, model mediaModel, m M) {
	h := &s.media.api
	finish := s.trackAPI(g, v.id, videoAPIPath, v.model)
	dir, file := "", ""
	status := "failed"
	defer func() {
		h.mu.Lock()
		if h.videos[v.id] != v || ctx.Err() != nil {
			status = "failed"
		}
		if status == "completed" {
			v.dir, v.file, v.progress = dir, filepath.Base(file), 100
		}
		v.status, v.finished = status, time.Now()
		h.mu.Unlock()
		if status != "completed" && dir != "" {
			_ = os.RemoveAll(dir)
		}
		if ctx.Err() != nil {
			status = "cancelled"
		}
		finish(status, nil)
	}()
	run, done, e := s.mediaTask(ctx, v.id, "")
	if e != nil {
		return
	}
	defer done()
	dir, e = os.MkdirTemp("", "bq-video-api-")
	if e != nil {
		return
	}
	update := func(m M) {
		h.mu.Lock()
		v.status = "in_progress"
		v.progress = max(v.progress, min(99, int(100*mediaFloat(m, "fraction", 0))))
		h.mu.Unlock()
	}
	update(nil)
	file, e = s.runSD(run, model, "video", dir, m, update)
	if e == nil && model.exe != "diffusers" {
		file, e = mediaMP4(run, dir, file)
	}
	if e != nil || run.Err() != nil || filepath.Dir(file) != dir {
		return
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return
	}
	defer root.Close()
	f, e := openMediaFile(root, filepath.Base(file), mediaVideoMax)
	if e != nil {
		return
	}
	defer f.Close()
	head := make([]byte, 12)
	if _, e = io.ReadFull(f, head); e != nil || string(head[4:8]) != "ftyp" {
		return
	}
	// Discard reference frames and intermediate files before publishing.
	if files, e := os.ReadDir(dir); e == nil {
		for _, entry := range files {
			if entry.Name() != filepath.Base(file) {
				_ = root.RemoveAll(entry.Name())
			}
		}
	}
	status = "completed"
}
func (h *visualAPIState) videoResource(w http.ResponseWriter, r *http.Request, key [32]byte, g apiGrant) {
	path := strings.TrimPrefix(r.URL.Path, videoAPIPath)
	notFound := func() { apiError(w, 404, "not_found", "Video not found") }
	h.mu.Lock()
	if path == "" {
		var items []*apiVideo
		for _, v := range h.videos {
			if v.allowed(key, g) {
				items = append(items, v)
			}
		}
		slices.SortFunc(items, func(a, b *apiVideo) int { return b.created.Compare(a.created) })
		rows := []M{}
		for _, v := range items {
			rows = append(rows, v.response())
		}
		h.mu.Unlock()
		if r.Method != "GET" {
			apiError(w, 405, "method_not_allowed", "Use GET or POST")
			return
		}
		respond(w, 200, M{"object": "list", "data": rows, "has_more": false})
		return
	}
	id, extra, hasExtra := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	v := h.videos[id]
	if !v.allowed(key, g) || hasExtra && extra != "content" {
		h.mu.Unlock()
		notFound()
		return
	}
	switch {
	case r.Method == "GET" && !hasExtra:
		result := v.response()
		h.mu.Unlock()
		respond(w, 200, result)
	case r.Method == "DELETE" && !hasExtra:
		h.removeVideo(id)
		h.mu.Unlock()
		respond(w, 200, M{"id": id, "object": "video.deleted", "deleted": true})
	case r.Method == "GET" && extra == "content":
		if v.status != "completed" {
			h.mu.Unlock()
			apiError(w, 409, "not_ready", "Video not ready")
			return
		}
		root, e := os.OpenRoot(v.dir)
		if e != nil {
			h.mu.Unlock()
			notFound()
			return
		}
		f, e := openMediaFile(root, v.file, mediaVideoMax)
		root.Close()
		h.mu.Unlock()
		if e != nil {
			notFound()
			return
		}
		defer f.Close()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "video/mp4")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "video.mp4", v.finished, f)
	default:
		h.mu.Unlock()
		apiError(w, 405, "method_not_allowed", "Use GET or DELETE")
	}
}
