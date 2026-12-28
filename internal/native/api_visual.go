package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	imageAPIPath = "/v1/images/generations"
	editAPIPath  = "/v1/images/edits"
	videoAPIPath = "/v1/videos"
)

var errVisualInput = errors.New("invalid visual input")

func parseVisualBody(w http.ResponseWriter, r *http.Request) (M, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 32<<20)
	content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if content != "multipart/form-data" {
		if content != "" && content != "application/json" {
			return nil, errVisualInput
		}
		var m M
		dec := json.NewDecoder(r.Body)
		if dec.Decode(&m) != nil || m == nil || dec.Decode(new(any)) != io.EOF {
			return nil, errVisualInput
		}
		return m, nil
	}
	parts, err := r.MultipartReader()
	if err != nil {
		return nil, errVisualInput
	}
	out := M{}
	for {
		part, e := parts.NextPart()
		if e == io.EOF {
			break
		}
		if e != nil || len(out) > 24 {
			return nil, errVisualInput
		}
		key := part.FormName()
		if key == "" || out[key] != nil {
			return nil, errVisualInput
		}
		if key == "image" || key == "mask" || key == "input_reference" {
			b, e := io.ReadAll(io.LimitReader(part, mediaPictureMax+1))
			if e != nil || len(b) == 0 || len(b) > mediaPictureMax {
				return nil, errVisualInput
			}
			out[key] = base64.StdEncoding.EncodeToString(b)
			continue
		}
		b, e := io.ReadAll(io.LimitReader(part, (64<<10)+1))
		if part.FileName() != "" || e != nil || len(b) > 64<<10 {
			return nil, errVisualInput
		}
		out[key] = string(b)
		switch key {
		case "n", "steps", "guidance", "seed", "fps", "num_frames", "strength":
			n, e := strconv.ParseFloat(string(b), 64)
			if e != nil {
				return nil, errVisualInput
			}
			out[key] = n
		}
	}
	return out, nil
}

// Build a fresh allowlisted payload, with no tool, provider, Hub or file
// options. Accept raster bytes only. Never dereference a client URL.
func visualPayload(path string, raw M) (M, error) {
	m := M{}
	video := path == videoAPIPath
	kind := "image"
	if video {
		kind = "video"
	}
	for k, v := range raw {
		switch k {
		case "model", "prompt", "negative_prompt", "size", "response_format", "output_format", "user":
			value, ok := v.(string)
			if !ok || strings.ContainsRune(value, 0) {
				return nil, errVisualInput
			}
			m[k] = value
		case "n", "steps", "seed", "guidance", "strength", "fps", "num_frames", "seconds":
			if k == "seconds" {
				if value, ok := v.(string); ok {
					n, e := strconv.Atoi(value)
					if e != nil {
						return nil, errVisualInput
					}
					v = float64(n)
				}
			}
			if _, ok := v.(float64); !ok {
				return nil, errVisualInput
			}
			m[k] = v
		case "image", "mask", "input_reference":
			if (path != editAPIPath && k != "input_reference") || video != (k == "input_reference") {
				return nil, errVisualInput
			}
			field := map[string]string{"image": "init_image", "mask": "mask_image", "input_reference": "first_frame"}[k]
			ref, e := mediaReference(str(raw, k), field, "input")
			if e != nil {
				return nil, errVisualInput
			}
			m[field] = base64.StdEncoding.EncodeToString(ref.data)
		default:
			return nil, errVisualInput
		}
	}
	if path == editAPIPath && m["init_image"] == nil {
		return nil, errVisualInput
	}
	id := str(m, "model")
	if !validModelRule(id) || strings.HasSuffix(id, "/*") {
		return nil, errVisualInput
	}
	if !slices.Contains([]string{"", "b64_json"}, str(m, "response_format")) ||
		!slices.Contains([]string{"", "png"}, str(m, "output_format")) {
		return nil, errVisualInput
	}
	if video && (m["n"] != nil || m["strength"] != nil || m["response_format"] != nil || m["output_format"] != nil) ||
		!video && (m["fps"] != nil || m["num_frames"] != nil || m["seconds"] != nil) {
		return nil, errVisualInput
	}
	if m["seconds"] != nil && m["num_frames"] != nil {
		return nil, errVisualInput
	}
	for _, item := range []struct {
		key      string
		min, max float64
		integer  bool
	}{
		{"n", 1, 4, true}, {"seed", -1, 4294967295, true}, {"steps", 1, 100, true}, {"guidance", 0, 50, false}, {"fps", 1, 60, true}, {"num_frames", 1, 345, true}, {"seconds", 1, 20, true}, {"strength", 0, 1, false},
	} {
		if validateRange(m, item.key, item.min, item.max, item.integer) != nil {
			return nil, errVisualInput
		}
	}
	if m["seed"] == nil || num(m, "seed") == -1 {
		m["seed"] = rand.IntN(2147483647)
	}
	if v := str(m, "size"); v != "" && v != "auto" {
		a, b, _ := strings.Cut(v, "x")
		w, e := strconv.Atoi(a)
		h, e2 := strconv.Atoi(b)
		if e != nil || e2 != nil || w < 64 || w > 4096 || h < 64 || h > 4096 || w%8 != 0 || h%8 != 0 || w*h > 4096*4096 ||
			fmt.Sprintf("%dx%d", w, h) != v {
			return nil, errVisualInput
		}
		m["width"], m["height"] = w, h
	}
	for _, k := range []string{"prompt", "negative_prompt"} {
		text := strings.ToLower(strings.TrimSpace(str(m, k)))
		if strings.HasPrefix(text, "@") || strings.HasPrefix(text, "--") || strings.Contains(text, "<lora:") {
			return nil, errVisualInput
		}
	}
	if validateVisual(kind, m) != nil {
		return nil, errVisualInput
	}
	return m, nil
}
func (s *Service) serveVisualAPI(w http.ResponseWriter, r *http.Request, g apiGrant) {
	h := &s.media.api
	if !authorizedVisual(r, g) || !h.settings().serve || s.member != nil {
		apiError(w, 404, "not_found", "Media API unavailable")
		return
	}
	key, _ := apiCredential(r)
	if strings.HasPrefix(r.URL.Path, videoAPIPath+"/") || r.URL.Path == videoAPIPath && r.Method != "POST" {
		h.videoResource(w, r, key, g)
		return
	}
	if r.Method != "POST" {
		apiError(w, 405, "method_not_allowed", "Use POST")
		return
	}
	h.mu.Lock()
	if h.active >= 4 {
		h.mu.Unlock()
		apiError(w, 429, "busy", "Too many pending media requests")
		return
	}
	h.active++
	h.mu.Unlock()
	released := false
	release := func() { h.mu.Lock(); h.active--; h.mu.Unlock() }
	defer func() {
		if !released {
			release()
		}
	}()
	raw, err := parseVisualBody(w, r)
	if err != nil {
		apiError(w, 400, "invalid_request", "Expected JSON or multipart data up to 32 MiB")
		return
	}
	m, err := visualPayload(r.URL.Path, raw)
	if err != nil {
		apiError(w, 400, "invalid_request", "Invalid media model, prompt, parameters or embedded image")
		return
	}
	kind := "image"
	if r.URL.Path == videoAPIPath {
		kind = "video"
	}
	id := str(m, "model")
	model, undo, e := s.selectVisual(r, g, kind, id)
	if e != nil {
		if errors.Is(e, noAccess) {
			apiError(w, 404, "model_not_found", "Media model unavailable")
		} else {
			apiError(w, 409, "model_not_ready", "Check the model, dependencies and available memory on the host")
		}
		return
	}
	if kind == "video" {
		released = s.createVideo(w, key, id, model, m, func() { defer release(); undo() }, g)
		if !released {
			undo()
		}
		return
	}
	defer undo()
	ctx, done, e := s.mediaTask(r.Context(), "", "")
	if e != nil {
		apiError(w, 503, "unavailable", "Media service unavailable")
		return
	}
	defer done()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	finish := s.trackAPI(g, "image-"+randomID(), r.URL.Path, id)
	status := "failed"
	defer func() {
		if ctx.Err() != nil {
			status = "cancelled"
		}
		finish(status, nil)
	}()
	result := []M{}
	total := 0
	for i := 0; i < max(1, num(m, "n")); i++ {
		req := maps.Clone(m)
		req["seed"] = (num(m, "seed") + i) & 0xffffffff
		b, e := s.localImage(ctx, model, req, nil)
		if e == nil {
			b, _, _, e = renderMediaPNG(b)
		}
		total += len(b)
		if e != nil || total > 64<<20 {
			apiError(w, 500, "generation_error", "Image generation failed or output too large")
			return
		}
		result = append(result, M{"b64_json": base64.StdEncoding.EncodeToString(b)})
	}
	status = "completed"
	respond(w, 200, M{"created": time.Now().Unix(), "data": result})
}
