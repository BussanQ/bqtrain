package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type visualAPIState struct {
	mu sync.Mutex
	// API selections must never mutate a user's interactive generation settings.
	warm   map[string]*visualSelection
	videos map[string]*apiVideo
	active int
	policy visualPolicy
}
type visualPolicy struct {
	serve, auto, release bool
	idle                 time.Duration
}

type visualSelection struct {
	id, kind, repo string
	model          mediaModel
	last           time.Time
	users          int
}

func visualPolicyFrom(m M) visualPolicy {
	p := visualPolicy{serve: m["serve_media"] == true, release: m["release_chat_for_media"] == true}
	p.auto = p.serve && m["media_switch"] == true
	if n := num(m, "media_idle_seconds"); n >= 60 && n <= 604800 {
		p.idle = time.Duration(n) * time.Second
	}
	return p
}
func updateVisualPolicy(r *http.Request, m, policy, old M) error {
	enabled := m["serve_media"] == true
	policy["serve_media"] = enabled
	policy["media_switch"] = enabled && m["media_switch"] == true
	policy["release_chat_for_media"] = m["release_chat_for_media"] == true
	if validateRange(m, "media_idle_seconds", 0, 604800, true) != nil ||
		num(m, "media_idle_seconds") > 0 && num(m, "media_idle_seconds") < 60 {
		return errors.New("媒体空闲时间应为 0 或 60 到 604800 秒")
	}
	policy["media_idle_seconds"] = num(m, "media_idle_seconds")
	for _, flag := range []string{"serve_media", "media_switch", "release_chat_for_media"} {
		if policy[flag] == true && old[flag] != true && (location(r.Context()).Remote || m["confirm_media"] != true) {
			return errors.New("请在服务本机确认启用媒体推理策略")
		}
	}
	return nil
}
func (h *visualAPIState) configure(m M) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := visualPolicyFrom(m)
	if h.videos == nil {
		h.videos = map[string]*apiVideo{}
	}
	if !p.auto || h.warm == nil {
		h.warm = map[string]*visualSelection{}
	}
	if !p.serve {
		for id := range h.videos {
			h.removeVideo(id)
		}
	}
	h.policy = p
}
func (h *visualAPIState) settings() visualPolicy {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.policy
}
func (h *visualAPIState) expire(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.policy.idle > 0 {
		for kind, entry := range h.warm {
			if entry.users == 0 && now.Sub(entry.last) >= h.policy.idle {
				delete(h.warm, kind)
			}
		}
	}
	for id, v := range h.videos {
		if !v.finished.IsZero() && now.Sub(v.finished) >= time.Hour {
			h.removeVideo(id)
		}
	}
}
func (h *visualAPIState) status() []M {
	h.mu.Lock()
	defer h.mu.Unlock()
	var rows []M
	for _, k := range []string{"image", "video"} {
		if sel := h.warm[k]; sel != nil {
			rows = append(rows, M{"id": sel.id, "kind": k, "last_used": sel.last.UnixMilli(), "users": sel.users})
		}
	}
	return rows
}

func visualPublicID(kind, source string) (string, string) {
	if validRepo(source) {
		return source, source
	}
	digest := sha256.Sum256([]byte(source))
	base := filepath.Base(source)
	if ext := filepath.Ext(base); isMediaWeight(base) {
		base = strings.TrimSuffix(base, ext)
	}
	if !modelAlias.MatchString(base) {
		base = "local"
	}
	return fmt.Sprintf("%s-%s-%x", kind, base, digest[:6]), ""
}
func canPublishVisual(m mediaModel) bool {
	return m.id != "" && m.review == nil && len(m.loras) == 0 && (m.exe == "sd-cli" || m.exe == "diffusers")
}
func authorizedVisual(r *http.Request, g apiGrant) bool {
	_, ok := apiCredential(r)
	return ok && !g.preview && g.resident == nil
}

// Only allow a model that the owner has selected or that is already on
// disk in the catalog. No path, engine arguments or download URL from a
// public request are ever passed to an inference worker.
func (s *Service) visualCandidates(p visualPolicy, g apiGrant) []visualSelection {
	if !p.serve || s.member != nil {
		return nil
	}
	seen := map[string]bool{}
	var out []visualSelection
	add := func(kind string, model mediaModel) {
		id, repo := visualPublicID(kind, model.id)
		if seen[id] || !g.allowsModel(id, repo) {
			return
		}
		seen[id] = true
		out = append(out, visualSelection{id: id, repo: repo, kind: kind, model: model})
	}
	for _, k := range []string{"image", "video"} {
		if model := s.selectedMedia(k); canPublishVisual(model) {
			add(k, model)
		}
	}
	if p.auto {
		for _, row := range s.visualCatalog() {
			if row["downloaded"] != true {
				continue
			}
			src := str(row, "id")
			kind := str(row, "kind")
			if src == "" || !validRepo(src) && !filepath.IsAbs(src) || kind != "image" && kind != "video" {
				continue
			}
			add(kind, mediaModel{id: src})
		}
	}
	return out
}
func (s *Service) visualAPIModels(r *http.Request, g apiGrant) []M {
	if !authorizedVisual(r, g) {
		return nil
	}
	h := &s.media.api
	p := h.settings()
	candidates := s.visualCandidates(p, g)
	var rows []M
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, entry := range candidates {
		sel := h.warm[entry.kind]
		rows = append(
			rows,
			M{
				"id":           entry.id,
				"object":       "model",
				"created":      0,
				"owned_by":     "bqtrain",
				"loaded":       entry.model.exe != "" || sel != nil && sel.id == entry.id,
				"capabilities": M{entry.kind: true},
			},
		)
	}
	return rows
}

func (s *Service) selectVisual(r *http.Request, g apiGrant, kind, id string) (mediaModel, func(), error) {
	h := &s.media.api
	p := h.settings()
	for _, c := range s.visualCandidates(p, g) {
		if c.kind != kind || c.id != id {
			continue
		}
		if c.model.exe != "" {
			return c.model, func() {}, nil
		}
		h.mu.Lock()
		old := h.warm[kind]
		if old != nil && old.id == id && h.policy.auto {
			old.users++
			h.mu.Unlock()
			return old.model, func() { h.release(old) }, nil
		}
		h.mu.Unlock()
		m := M{"model_path": c.model.id}
		if s.usePipeline(m) {
			if !filepath.IsAbs(c.model.id) {
				m["model_path"] = s.cachedPipeline(c.model.id)
			}
			if !filepath.IsAbs(str(m, "model_path")) || diffusionIndex(str(m, "model_path")) == "" {
				return mediaModel{}, nil, noAccess
			}
			m["engine"] = "diffusers"
		}
		// Never query the Hub from an automatic load. Missing weights or an
		// unreviewed pipeline fail closed even when a host has Hub credentials.
		m["_api_local_only"] = true
		c.model.token = randomID()
		if e := s.prepareVisual(apiLoadRequest(r), kind, m, &mediaLoad{}, &c.model); e != nil {
			return mediaModel{}, nil, e
		}
		if !canPublishVisual(c.model) {
			return mediaModel{}, nil, noAccess
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if !h.policy.auto {
			return mediaModel{}, nil, noAccess
		}
		c.users, c.last = 1, time.Now()
		h.warm[kind] = &c
		return c.model, func() { h.release(&c) }, nil
	}
	return mediaModel{}, nil, noAccess
}
func (h *visualAPIState) release(c *visualSelection) {
	h.mu.Lock()
	defer h.mu.Unlock()
	c.users--
	c.last = time.Now()
}

// Release only idle models, under an explicit local owner preference.
// A queued request can never cancel an active chat or a loading operation.
func (s *Service) yieldChatForMedia(ctx context.Context) error {
	if s.member != nil || !s.media.api.settings().release {
		return nil
	}
	s.mu.Lock()
	if s.loading != nil || s.closing {
		s.mu.Unlock()
		return errors.New("模型正在切换，请稍后再试")
	}
	var wait []<-chan struct{}
	for _, srv := range s.models {
		if s.idleAPIOnly && !srv.apiLoaded || s.inUse(srv) != 0 || srv.done == nil || srv.cancel == nil ||
			slices.Contains(wait, (<-chan struct{})(srv.done)) {
			continue
		}
		wait = append(wait, srv.done)
		s.retireWithSlots(srv)
	}
	s.mu.Unlock()
	for _, finished := range wait {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-finished:
		}
	}
	return nil
}
