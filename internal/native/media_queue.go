package native

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
)

type sequenceKey struct{}

func endRequested(ctx context.Context) bool {
	flag, _ := ctx.Value(sequenceKey{}).(*atomic.Bool)
	return flag != nil && flag.Load()
}

type mediaJob struct {
	end                      atomic.Bool
	sequence                 bool
	id, kind, prompt, status string
	created, length          int64
	ctx                      context.Context
	cancel, release          func()
	model                    mediaModel
	request, progress        M
	records                  []M
	err                      error
	done                     chan struct{}
}

type mediaQueue struct {
	pending, history []*mediaJob
	current          *mediaJob
	worker           bool
}

func (q *mediaQueue) jobs() []*mediaJob {
	items := make([]*mediaJob, 0, len(q.pending)+len(q.history)+1)
	if q.current != nil {
		items = append(items, q.current)
	}
	items = append(items, q.pending...)
	return append(items, q.history...)
}

func (j *mediaJob) snapshot() M {
	m := M{
		"id":         j.id,
		"status":     j.status,
		"phase":      j.status,
		"created_at": j.created,
		"prompt":     j.prompt,
		"active":     j.status == "running" || j.status == "queued",
	}
	if j.kind == "video" {
		m["video_id"] = j.id
		if len(j.records) > 0 {
			m["video"] = j.records[0]
		}
	} else if len(j.records) > 0 {
		ids := []string{}
		for _, record := range j.records {
			ids = append(ids, str(record, "id"))
		}
		m["image_ids"] = ids
	}
	if j.err != nil {
		m["error"] = j.err.Error()
	}
	if j.status == "running" {
		m["end_requested"], m["can_end_sequence"] = j.end.Load(), j.sequence
		maps.Copy(m, j.progress)
	}
	if j.status == "completed" {
		m["fraction"] = 1
	}
	return m
}

func (s *Service) visualQueue(r *http.Request, kind, path string, m M) (any, error) {
	h := &s.media
	q := h.queues[kind]
	if r.Method == "POST" && (path == "generate" || path == "queue") {
		return s.submitVisual(r, kind, path == "queue" || kind == "video", m)
	}
	var release func()
	h.mu.Lock()
	defer func() {
		h.mu.Unlock()
		if release != nil {
			release()
		}
	}()
	if r.Method == "GET" && path == "queue" {
		out := []M{}
		for _, job := range q.jobs() {
			out = append(out, job.snapshot())
		}
		return M{"jobs": out}, nil
	}
	if r.Method == "GET" && path == "generate-progress" {
		id := r.URL.Query().Get("video_id")
		if id == "" {
			id = r.URL.Query().Get("cancel_id")
		}
		for _, job := range q.jobs() {
			if job.id == id || id == "" && job == q.current {
				info := job.snapshot()
				if r.URL.Query().Get("preview") != "true" {
					delete(info, "preview")
				}
				return info, nil
			}
		}
		return M{"active": false}, nil
	}
	if r.Method != "POST" {
		return nil, errMediaRoute
	}
	if path == "generate/end-sequence" {
		if current := q.current; current != nil && current.sequence && str(m, "cancel_id") == current.id {
			current.end.Store(true)
			return M{"ending": true}, nil
		}
		return M{"ending": false}, nil
	}
	var id, action string
	if path == "generate/cancel" {
		action = "cancel"
		id = str(m, "video_id")
		if kind == "image" {
			id = str(m, "cancel_id")
		}
		if id == "" && q.current != nil && kind == "image" {
			id = q.current.id
		}
	} else if tail, ok := strings.CutPrefix(path, "queue/"); ok {
		id, action, _ = strings.Cut(tail, "/")
	}
	if id == "" || action != "move" && action != "cancel" {
		return nil, errMediaRoute
	}
	if action == "cancel" && q.current != nil && q.current.id == id {
		q.current.cancel()
		return M{"cancelled": true}, nil
	}
	for i, j := range q.pending {
		if j.id != id {
			continue
		}
		if action == "move" {
			index := num(m, "index")
			if index < 0 || index >= len(q.pending) {
				return nil, errors.New("无效的队列位置")
			}
			q.pending = slices.Delete(q.pending, i, i+1)
			q.pending = slices.Insert(q.pending, index, j)
			return M{"moved": true}, nil
		}
		q.pending = slices.Delete(q.pending, i, i+1)
		j.cancel()
		q.settle(j, nil, context.Canceled)
		release = j.release
		return M{"cancelled": true}, nil
	}
	return M{"cancelled": false}, nil
}

func (s *Service) submitVisual(r *http.Request, kind string, async bool, m M) (any, error) {
	if err := validateVisual(kind, m); err != nil {
		return nil, err
	}
	model := s.selectedMedia(kind)
	if m["detailer"] != nil {
		if kind != "image" || str(m, "provider_id") != "" || r.Context().Value(limitedRemoteKey{}) == true {
			return nil, noAccess
		}
		if _, e := s.detailConfig(model, obj(m["detailer"])); e != nil {
			return nil, e
		}
	}
	if m["embeddings"] != nil &&
		(s.member != nil || r.Context().Value(limitedRemoteKey{}) == true || str(m, "provider_id") != "" || model.exe != "diffusers") {
		return nil, noAccess
	}
	delete(m, "_cell")
	delete(m, "_experiment")
	if m["combine_batch"] == true {
		if kind != "image" {
			return nil, errMediaRoute
		}
		if err := batchEligible(model, m); err != nil {
			return nil, err
		}
		if _, err := newImageBatch(m, num(m, "batch_size")); err != nil {
			return nil, err
		}
	}
	if m["xy"] != nil {
		if kind != "image" {
			return nil, errMediaRoute
		}
		if _, _, e := gridParameters(model, m); e != nil {
			return nil, e
		}
	}
	if str(m, "provider_id") == "" {
		if model.id == "" {
			return nil, errors.New("请选择本机模型或媒体提供商")
		}
		if s.member != nil {
			if filepath.IsAbs(model.id) {
				if _, e := s.memberWeight(model.id, ""); e != nil {
					return nil, noAccess
				}
			} else {
				g, e := s.member.grant()
				if e != nil || !g.allowsModel("", model.id) {
					return nil, noAccess
				}
			}
		}
		if kind == "video" {
			if err := videoConditioning(model, m); err != nil {
				return nil, err
			}
		}
		if id := str(m, "expected_load_id"); id != "" && model.token != id {
			return nil, errors.New("媒体模型已变更，请刷新后重试")
		}
	}
	if kind == "video" && model.exe != "diffusers" && mediaBinary("ffprobe") == "" &&
		(str(m, "provider_id") == "" || s.TrainingPython() == "") {
		return nil, errors.New("请先配置 ffprobe 以验证和保存视频")
	}
	id := str(m, "cancel_id")
	if id == "" {
		id = randomID()
	}
	parent := r.Context()
	if async {
		parent = s.ctx
	}
	ctx, release, err := s.mediaTask(parent, kind+"-"+id, str(m, "provider_id"))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	job := &mediaJob{
		id:      id,
		kind:    kind,
		ctx:     ctx,
		cancel:  cancel,
		release: release,
		model:   model,
		request: m,
		status:  "queued",
		created: now(),
		prompt:  str(m, "prompt"),
		length:  r.ContentLength,
		done:    make(chan struct{}),
	}
	job.sequence = kind == "image" && str(m, "provider_id") == "" && m["combine_batch"] != true &&
		(num(m, "batch_size") > 1 || m["xy"] != nil)
	if job.sequence {
		job.ctx = context.WithValue(ctx, sequenceKey{}, &job.end)
	}
	if job.length < 0 {
		job.length = 128 << 20
	}
	h := &s.media
	h.mu.Lock()
	q := h.queues[kind]
	pending := job.length
	for _, other := range q.pending {
		pending += other.length
	}
	if len(q.pending) >= 24 || pending > 256<<20 ||
		slices.ContainsFunc(q.history, func(x *mediaJob) bool { return x.id == id }) {
		h.mu.Unlock()
		cancel()
		release()
		return nil, errors.New("队列已满或任务编号重复")
	}
	q.pending = append(q.pending, job)
	started := job.snapshot()
	if !q.worker {
		q.worker = true
		s.wg.Add(1)
		go s.runMediaQueue(q)
	}
	h.mu.Unlock()
	if async {
		return started, nil
	}
	select {
	case <-job.done:
		if job.err != nil {
			return nil, job.err
		}
		if m["xy"] != nil && len(job.records) > 0 && job.records[0]["workflow"] == "xy" {
			return M{"images": job.records[1:], "grid": job.records[0]}, nil
		}
		return M{"images": job.records}, nil
	case <-r.Context().Done():
		cancel()
		return nil, r.Context().Err()
	}
}

// Only metadata is retained, and only for the latest jobs. Raw reference
// assets, provider material and generation arguments are released promptly.
func (q *mediaQueue) settle(j *mediaJob, records []M, err error) {
	j.err, j.records = err, records
	j.request, j.progress = nil, nil
	j.model = mediaModel{}
	switch {
	case errors.Is(err, context.Canceled):
		j.status = "cancelled"
	case err != nil:
		j.status = "failed"
	default:
		j.status = "completed"
	}
	q.history = append([]*mediaJob{j}, q.history[:min(len(q.history), 19)]...)
	close(j.done)
}

func (s *Service) runMediaQueue(q *mediaQueue) {
	defer s.wg.Done()
	h := &s.media
	for {
		h.mu.Lock()
		if len(q.pending) == 0 {
			q.worker = false
			h.mu.Unlock()
			return
		}
		j := q.pending[0]
		q.current, j.status = j, "running"
		q.pending = slices.Delete(q.pending, 0, 1)
		h.mu.Unlock()
		update := func(m M) {
			h.mu.Lock()
			if m["preview"] == nil && j.progress["preview"] != nil {
				m["preview"], m["preview_seq"] = j.progress["preview"], j.progress["preview_seq"]
			}
			j.progress = m
			h.mu.Unlock()
		}
		var out []M
		err := j.ctx.Err()
		if err == nil && !s.owner() {
			err = noAccess
		}
		if err == nil {
			if j.kind == "image" {
				out, err = s.renderImages(j.ctx, j.model, j.request, update)
			} else {
				out, err = s.renderVideo(j.ctx, j.model, j.request, update)
			}
		}
		if j.ctx.Err() != nil && err != nil {
			err = j.ctx.Err()
		}
		j.cancel()
		h.mu.Lock()
		q.current = nil
		q.settle(j, out, err)
		h.mu.Unlock()
		j.release()
	}
}
