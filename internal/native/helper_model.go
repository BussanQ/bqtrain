package native

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

const (
	helperModel    = "unsloth/Qwen3-0.6B-GGUF"
	helperVariant  = "Q4_K_M"
	helperFilename = "Qwen3-0.6B-Q4_K_M.gguf"
)

func helperDisabled() bool { return os.Getenv("BQTRAIN_DISABLE_HELPER") == "1" }
func (s *Service) helperFile() string {
	if helperDisabled() || s.member != nil {
		return ""
	}
	if path := s.cachedMedia(helperModel, helperFilename); path != "" {
		if st, e := os.Stat(path); e == nil && st.Mode().IsRegular() && st.Size() > 8 && st.Size() <= 512<<20 {
			return path
		}
	}
	return ""
}

func helperRevision(x manifest) (string, error) {
	files := x.plans()[helperVariant]
	if !revision.MatchString(x.SHA) || len(files) != 1 || files[0].Name != helperFilename || files[0].Size <= 0 ||
		files[0].Size > 512<<20 {
		return "", errors.New("辅助模型版本、文件或大小已变化，请检查模型仓库")
	}
	return x.SHA, nil
}

// No sample, user-provided token, session header or requested URL ever
// crosses from a mapping request to the model download.
func (s *Service) prepareHelper(ctx context.Context, download bool) (string, error) {
	if !s.owner() || s.member != nil || helperDisabled() {
		return "", noAccess
	}
	if file := s.helperFile(); file != "" {
		return file, nil
	}
	if !download {
		return "", errors.New("辅助模型尚未缓存")
	}
	r, _ := http.NewRequestWithContext(ctx, "GET", "/", nil)
	origin, e := s.modelOrigin(r, helperModel, "")
	if e != nil {
		return "", e
	}
	x, e := origin.manifest(ctx)
	if e != nil {
		return "", e
	}
	rev, e := helperRevision(x)
	if e != nil {
		return "", e
	}
	d, shared, e := s.startDownload(origin, helperModel, helperVariant, "", "", "helper", "", rev, nil)
	if e != nil {
		return "", e
	}
	select {
	case <-ctx.Done():
		if !shared {
			d.cancel()
		}
		return "", ctx.Err()
	case <-d.done:
		if d.state != "complete" || filepath.Base(d.path) != helperFilename {
			return "", errors.New("辅助模型下载未完成，请检查下载记录")
		}
		return d.path, nil
	}
}

// The helper is a private, single-use CPU worker. Never put it into
// s.models, replace the user's chat model or export it through /v1.
func (s *Service) helperCompletion(parent context.Context, m M, download bool) (M, error) {
	if location(parent).Remote || s.member != nil || parent.Value(limitedRemoteKey{}) == true || helperDisabled() {
		return nil, noAccess
	}
	dir, _ := s.engineDir()
	if dir == "" {
		return nil, errors.New("辅助映射需要 llama.cpp")
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	select {
	case s.startup.helper <- struct{}{}:
		defer func() { <-s.startup.helper }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	path, e := s.prepareHelper(ctx, download)
	if e != nil {
		return nil, e
	}
	release, e := s.compute.reserve(ctx, "helper", false, false, cancel)
	if e != nil {
		return nil, e
	}
	defer release()
	s.mu.Lock()
	if s.closing || s.update["state"] == "running" {
		s.mu.Unlock()
		return nil, noAccess
	}
	s.helperPath = path
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.helperPath = ""; s.mu.Unlock() }()
	if _, e = readBaseGGUF(path); e != nil {
		return nil, e
	}
	srv := &server{
		id:            helperModel,
		q:             helperVariant,
		engine:        "llama.cpp",
		file:          path,
		privateHelper: true,
		key:           randomID(),
		alias:         "helper-" + randomID(),
		ctx:           4096,
		done:          make(chan struct{}),
	}
	args := []string{
		"--model",
		path,
		"--alias",
		srv.alias,
		"--no-webui",
		"--jinja",
		"--parallel",
		"1",
		"--device",
		"none",
		"--n-gpu-layers",
		"0",
		"--no-kv-offload",
		"--no-op-offload",
		"--ctx-size",
		"4096",
		"--threads",
		"4",
		"--no-warmup",
	}
	if e = s.spawn(ctx, dir, srv, args); e != nil {
		return nil, e
	}
	defer func() { srv.cancel(); <-srv.done }()
	request := M{
		"messages":        m["messages"],
		"temperature":     0,
		"max_tokens":      512,
		"enable_thinking": false,
		"stream":          false,
	}
	if n := num(m, "max_tokens"); n > 0 && n < 512 {
		request["max_tokens"] = n
	}
	res, e := s.complete(ctx, srv, request)
	if e != nil {
		return nil, e
	}
	return readDataModelResponse(res)
}
