package native

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Keep media sessions separate from the chat inference engine. A provider
// request must never load, replace or cancel a chat model.
type mediaState struct {
	api     visualAPIState
	helpers map[string]*visualAssistant
	restyle restyleJob
	files   sync.Mutex
	gpu     chan struct{}
	queues  map[string]*mediaQueue
	mu      sync.Mutex
	running map[string]context.CancelFunc
	models  map[string]mediaModel
	loads   map[string]*mediaLoad
}

func (s *Service) initMedia() error {
	if _, e := s.db.Exec(dictationDDL); e != nil {
		return e
	}
	s.media.gpu = make(chan struct{}, 1)
	s.media.queues = map[string]*mediaQueue{"image": {}, "video": {}}
	s.media.running = make(map[string]context.CancelFunc)
	s.media.models = map[string]mediaModel{}
	s.media.loads = map[string]*mediaLoad{}
	s.media.helpers = map[string]*visualAssistant{"segment": {}, "prompt-upsampler": {}, "upscale": {}}
	return nil
}

func (s *Service) mediaBusy() bool {
	s.media.mu.Lock()
	defer s.media.mu.Unlock()
	return len(s.media.running) != 0
}

func mediaRoute(p string) bool {
	switch p {
	case "models/diffusion-loras", "models/diffusion-controlnets", "models/diffusion-embeddings":
		return true
	}
	if strings.HasPrefix(p, "providers/") {
		_, rest, ok := strings.Cut(strings.TrimPrefix(p, "providers/"), "/")
		return ok && (rest == "voices" || rest == "speech-models")
	}
	return strings.HasPrefix(p, "inference/media/") || strings.HasPrefix(p, "inference/audio/") ||
		strings.HasPrefix(p, "inference/video/") ||
		strings.HasPrefix(p, "inference/images/")
}

var errMediaRoute = errors.New("无效的媒体请求")

func (s *Service) mediaHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	v, err := s.handleMedia(w, r, p, m)
	var upstream *mediaProviderError
	if errors.As(err, &upstream) {
		// ApiError adds the HTTP status. Queue snapshots include it via Error().
		fail(w, upstream.status, errors.New(upstream.reason))
		return nil, sent
	}
	if errors.Is(err, errMediaRoute) || errors.Is(err, errMediaMissing) {
		fail(w, http.StatusNotFound, err)
		return nil, sent
	}
	return v, err
}

func (s *Service) handleMedia(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	if p == cosmosBase || strings.HasPrefix(p, cosmosBase+"/") {
		return s.cosmosGuard(r, p, m)
	}
	switch p {
	case sttRoute, sttRoute + "/cancel", sttRoute + "-status":
		return s.speechTransfer(r, p, m)
	}
	if r.Method == "GET" {
		switch p {
		case "inference/media/providers":
			return s.mediaProviders()
		case "inference/media/catalog":
			return s.mediaCatalog(false), nil
		case "inference/media/engines":
			info := mediaEngines()
			info["whisper-cli"] = s.sttBinary("gguf") != ""
			info["audiocpp_cli"] = s.audioCLI() != ""
			info["llama-mtmd-cli"] = s.mtmdCLI() != ""
			info["计算环境"] = s.TrainingPython() != ""
			for k, v := range s.cpuVideoSettings() {
				info[k] = v
			}
			return info, nil
		case "models/diffusion-embeddings":
			if r.Context().Value(limitedRemoteKey{}) == true {
				return nil, noAccess
			}
			return s.mediaEmbeddings(), nil
		case "models/diffusion-loras", "models/diffusion-controlnets":
			return s.mediaAdapters(strings.HasSuffix(p, "controlnets")), nil
		}
	}
	if strings.HasPrefix(p, "providers/") {
		return s.mediaProviderList(r, p)
	}
	kind, path, _ := strings.Cut(strings.TrimPrefix(p, "inference/"), "/")
	if kind != "audio" && kind != "images" && kind != "video" {
		return nil, errMediaRoute
	}
	if kind == "images" {
		if key, action, _ := strings.Cut(path, "/"); key == "segment" || key == "prompt-upsampler" || key == "upscale" {
			return s.mediaAssist(r, key, action, m)
		}
		kind = "image"
	}
	if kind == "image" && path == "batching/race" || kind == "video" && path == "fused-guidance/race" {
		return s.compareRendering(r, kind, m)
	}
	if kind != "audio" && path == "presets" {
		return s.visualPresets(r, kind, m)
	}
	if collection, tail, _ := strings.Cut(path, "/"); collection == "gallery" {
		return s.mediaCollection(w, r, kind, tail, m)
	}
	if kind == "video" && strings.HasPrefix(path, "restyle/setup") {
		return s.transferSetup(r, path, m)
	}
	if kind == "video" && (path == "restyle" || strings.HasPrefix(path, "restyle/")) {
		return s.mediaRestyle(w, r, strings.TrimPrefix(strings.TrimPrefix(path, "restyle"), "/"))
	}
	if kind == "audio" {
		return s.mediaAudio(w, r, path, m)
	}
	if r.Method == "GET" {
		switch path {
		case "status":
			return s.mediaStatus(kind), nil
		case "load-progress":
			return s.mediaProgress(kind), nil
		}
	}
	if r.Method == "POST" {
		switch path {
		case "download-plan":
			return s.mediaPlan(r, kind, m)
		case "load":
			return s.loadMedia(r, kind, m)
		case "unload":
			return s.unloadMedia(kind, str(m, "expected_load_id"), "")
		}
	}
	return s.visualQueue(r, kind, path, m)
}

// Track a foreground operation for the shutdown prompt. Provider changes and
// owner logout also cancel the transport via the same guard used for chat.
func (s *Service) mediaTask(parent context.Context, id, provider string) (context.Context, func(), error) {
	if id == "" {
		id = randomID()
	}
	if !mediaID.MatchString(id) {
		return nil, nil, errors.New("无效的媒体任务编号")
	}
	ctx, stop := s.agentContext(parent, "provider:"+provider)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	h := &s.media
	h.mu.Lock()
	if h.running[id] != nil {
		h.mu.Unlock()
		cancel()
		stop()
		return nil, nil, errors.New("相同编号的媒体任务正在进行")
	}
	h.running[id] = cancel
	h.mu.Unlock()
	return ctx, func() {
		cancel()
		stop()
		h.mu.Lock()
		delete(h.running, id)
		h.mu.Unlock()
	}, nil
}
