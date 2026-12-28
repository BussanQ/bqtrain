package native

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "golang.org/x/image/webp"
)

// No checkpoint paths, process aliases, history, tool execution or desktop
// capabilities cross this listener. Named inference keys are stored only as digests.
func (srv *server) publicID() string {
	sum := sha256.Sum256([]byte(srv.file))
	return fmt.Sprintf("%s-%x", strings.TrimSuffix(filepath.Base(srv.displayName()), ".gguf"), sum[:6])
}

// The web origin accepts only persisted, revocable keys for machine clients.
// The desktop's ephemeral key and the loopback exemption stay local.
func (s *Service) ServeWebAPI(w http.ResponseWriter, r *http.Request) {
	digest, ok := apiCredential(r)
	if ok && s.owner() {
		if grant, valid := s.authorizedAPIKey(digest[:]); valid {
			grant.full = false
			s.serveAPI(w, r, grant)
			return
		}
	}
	w.Header().Set("WWW-Authenticate", "Bearer")
	apiError(w, 401, "invalid_api_key", "Unauthorized")
}
func (s *Service) startAPI(port int) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing || s.public != nil {
		return "", errors.New("请先关闭当前接口")
	}
	ln, e := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if e != nil {
		return "", e
	}
	key := "bq-" + randomID()
	digest := sha256.Sum256([]byte("Bearer " + key))
	h := &http.Server{
		Addr:              ln.Addr().String(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      31 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16384,
	}
	h.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		got, validCredential := apiCredential(r)
		allowed, keyless := s.apiOrigin(w, r)
		if allowed && r.Host == h.Addr && r.Method == "OPTIONS" && r.Header.Get("Origin") != "" {
			w.WriteHeader(204)
			return
		}
		if r.Host != h.Addr || !allowed || !keyless && !validCredential || s.OwnerActive != nil && !s.OwnerActive() {
			w.Header().Set("WWW-Authenticate", "Bearer")
			apiError(w, 401, "invalid_api_key", "Unauthorized")
			return
		}
		s.mu.Lock()
		if s.closing || s.public != h {
			s.mu.Unlock()
			apiError(w, 503, "unavailable", "API disabled")
			return
		}
		s.wg.Add(1)
		s.mu.Unlock()
		defer s.wg.Done()
		var grant apiGrant
		if !keyless && subtle.ConstantTimeCompare(got[:], digest[:]) != 1 {
			var valid bool
			grant, valid = s.authorizedAPIKey(got[:])
			if !valid {
				w.Header().Set("WWW-Authenticate", "Bearer")
				apiError(w, 401, "invalid_api_key", "Unauthorized")
				return
			}
		}
		if r.URL.Path == "/mcp" {
			s.serveMCP(w, r, grant)
			return
		}
		s.serveAPI(w, r, grant)
	})
	s.public = h
	s.wg.Add(1)
	go func() { defer s.wg.Done(); _ = h.Serve(ln) }()
	return key, nil
}

func (s *Service) stopAPI() {
	s.mu.Lock()
	h := s.public
	s.public = nil
	s.publishedTools = nil
	s.mu.Unlock()
	if h != nil {
		_ = h.Close()
	}
}

func apiError(w http.ResponseWriter, status int, code, message string) {
	kind := "invalid_request_error"
	if status == 401 {
		kind = "authentication_error"
	} else if status >= 500 {
		kind = "server_error"
	} else if status == 429 {
		kind = "rate_limit_error"
	}
	respond(w, status, M{"error": M{"message": message, "type": kind, "param": nil, "code": code}})
}

func (s *Service) serveAPI(w http.ResponseWriter, r *http.Request, grant apiGrant) {
	var private *Service
	if grant.account != "" {
		if instance, ok := s.accountsOnline.Load(grant.account); ok && instance.(*Service).owner() {
			private = instance.(*Service)
		}
	}
	aliases := obj(s.get("bq_model_aliases", nil))
	publicName := func(srv *server) string {
		id := srv.publicID()
		if alias := str(aliases, id); alias != "" {
			return alias
		}
		return id
	}
	if strings.HasPrefix(r.URL.Path, videoAPIPath+"/") {
		s.serveVisualAPI(w, r, grant)
		return
	}
	switch r.URL.Path {
	case imageAPIPath, editAPIPath, videoAPIPath:
		s.serveVisualAPI(w, r, grant)
		return
	case "/v1/models":
		if r.Method != "GET" {
			apiError(w, 405, "method_not_allowed", "Use GET")
			return
		}
		rows := []M{}
		switches := s.apiSwitches()
		if grant.resident != nil {
			switches = nil
		}
		if private != nil {
			private.mu.Lock()
			for _, model := range private.models {
				if !model.stopping && grant.allowsModel(model.publicID(), model.repo) {
					rows = append(
						rows,
						M{
							"id":             model.publicID(),
							"object":         "model",
							"created":        0,
							"owned_by":       "account",
							"context_length": model.ctx,
							"capabilities":   M{"vision": false, "tools": false},
						},
					)
				}
			}
			private.mu.Unlock()
		}
		s.mu.Lock()
		for _, srv := range s.models {
			if srv.stopping || grant.resident != nil && grant.resident != srv ||
				!grant.allowsModel(srv.publicID(), srv.repo) {
				continue
			}
			delete(switches, srv.publicID())
			rows = append(
				rows,
				M{
					"id":                 publicName(srv),
					"object":             "model",
					"created":            0,
					"owned_by":           "bqtrain",
					"context_length":     srv.ctx,
					"max_context_length": srv.ctx,
					"context_estimated":  srv.contextEstimated,
					"capabilities":       M{"vision": !grant.preview && srv.vision, "tools": srv.tools},
				},
			)
		}
		s.mu.Unlock()
		for id, entry := range switches {
			if !grant.allowsModel(id, str(obj(entry), "repo")) {
				continue
			}
			name := str(aliases, id)
			if name == "" {
				name = id
			}
			rows = append(
				rows,
				M{
					"id":             name,
					"object":         "model",
					"owned_by":       "bqtrain",
					"context_length": obj(entry)["context"],
					"loaded":         false,
				},
			)
		}
		if id := s.encoderID(); id != "" && grant.allows(id) {
			rows = append(
				rows,
				M{
					"id":           id,
					"object":       "model",
					"created":      0,
					"owned_by":     "bqtrain",
					"capabilities": M{"embeddings": true},
				},
			)
		}
		rows = append(rows, s.visualAPIModels(r, grant)...)
		for _, id := range s.publicDecisions() {
			if grant.allows(id) {
				rows = append(
					rows,
					M{"id": id, "object": "model", "owned_by": "bqtrain", "capabilities": M{"systemone": true}},
				)
			}
		}
		respond(w, 200, M{"object": "list", "data": rows})
		return
	case "/v1/systemone":
		s.decisionAPI(w, r, grant)
		return
	case "/v1/embeddings":
		s.embeddingAPI(w, r, grant)
		return
	case "/v1/chat/completions", responsePath, messagePath, countPath:
		if r.Method != "POST" {
			apiError(w, 405, "method_not_allowed", "Use POST")
			return
		}
	default:
		apiError(w, 404, "not_found", "Unknown endpoint")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
	if err != nil {
		apiError(w, 413, "request_too_large", "Request exceeds 8 MiB")
		return
	}
	var m M
	protocol := clientProtocol{path: r.URL.Path}
	if json.Unmarshal(raw, &m) != nil || m == nil {
		apiError(w, 400, "invalid_request", "Expected a JSON object")
		return
	}
	m, err = protocol.normalize(m)
	if err != nil {
		apiError(w, 400, "invalid_request", err.Error())
		return
	}
	if !validCompletionFor(m, !grant.preview) {
		apiError(
			w,
			400,
			"invalid_request",
			"Expected model, text or embedded image messages and supported chat parameters",
		)
		return
	}
	model := str(m, "model")
	if private != nil {
		private.mu.Lock()
		for _, v := range private.models {
			if !v.stopping && model == v.publicID() && grant.allowsModel(v.publicID(), v.repo) && !private.closing {
				s = private
				aliases = nil
				s.wg.Add(1)
				defer s.wg.Done()
				break
			}
		}
		private.mu.Unlock()
	}
	if err := s.ensureAPIModel(r, model, aliases, grant); err != nil {
		apiError(w, 409, "model_unavailable", "Automatic model loading failed. Check local resources and authorization.")
		return
	}
	s.mu.Lock()
	var srv *server
	for _, v := range s.models {
		if !v.stopping && (grant.resident == nil || grant.resident == v) && grant.allowsModel(v.publicID(), v.repo) &&
			(model == v.publicID() || model == publicName(v)) {
			srv = v
			break
		}
	}
	if srv == nil {
		s.mu.Unlock()
		apiError(w, 404, "model_not_found", "Model is not loaded")
		return
	}
	if !srv.vision && hasImageParts(m) {
		s.mu.Unlock()
		apiError(w, 400, "unsupported_parameter", "Image input requires a vision model")
		return
	}
	if !srv.tools && (m["tools"] != nil || m["tool_choice"] != nil) {
		s.mu.Unlock()
		apiError(w, 400, "unsupported_parameter", "Tool calling unavailable")
		return
	}
	if s.inUse(srv) >= 16 {
		s.mu.Unlock()
		apiError(w, 429, "busy", "Too many pending requests")
		return
	}
	id := "api-" + randomID()
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	s.active[id] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	defer s.releaseGeneration(id)
	if grant.preview {
		model = "preview"
	}
	finish := s.trackAPI(grant, id, r.URL.Path, model)
	status := "failed"
	var usage M
	defer func() {
		if r.Context().Err() != nil {
			status = "cancelled"
		}
		finish(status, usage)
	}()
	defer cancel()
	if v := m["max_completion_tokens"]; v != nil {
		m["max_tokens"] = v
		delete(m, "max_completion_tokens")
	}
	if protocol.path == countPath {
		n, e := srv.count(ctx, m)
		if e != nil || n <= 0 {
			w.Header().Set("X-BQTrain-Estimated", "true")
			n = roughTokens(encode(m["tools"]))
			for _, msg := range list(m["messages"]) {
				n += contextMessageSize(obj(msg))
			}
		}
		usage = M{"prompt_tokens": n, "completion_tokens": 0}
		status = "completed"
		respond(w, 200, M{"input_tokens": n})
		return
	}
	res, e := s.complete(ctx, srv, m)
	if e != nil {
		apiError(w, 502, "engine_error", "Inference interrupted")
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		if res.StatusCode >= 400 && res.StatusCode < 500 {
			apiError(w, 400, "invalid_request", "Check messages, context length and sampling parameters")
		} else {
			apiError(w, 502, "engine_error", "Inference failed")
		}
		return
	}
	if protocol.path == messagePath || protocol.path == responsePath {
		var ok bool
		usage, ok = protocol.write(w, res.Body, model, m["stream"] == true)
		if ok {
			status = "completed"
		}
		return
	}
	if m["stream"] != true {
		var body M
		if json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&body) != nil || len(list(body["choices"])) == 0 {
			apiError(w, 502, "engine_error", "Invalid engine response")
			return
		}
		status = "completed"
		usage = obj(body["usage"])
		respond(w, 200, publicCompletion(body, model, false))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	ctl := http.NewResponseController(w)
	scan := bufio.NewScanner(res.Body)
	scan.Buffer(make([]byte, 65536), 16<<20)
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		line = strings.TrimSpace(line)
		if line == "[DONE]" {
			status = "completed"
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		var chunk M
		if json.Unmarshal([]byte(line), &chunk) != nil || chunk["error"] != nil || list(chunk["choices"]) == nil {
			break
		}
		if chunk["usage"] != nil {
			usage = obj(chunk["usage"])
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", encode(publicCompletion(chunk, model, true))); err != nil ||
			ctl.Flush() != nil {
			return
		}
	}
	fmt.Fprint(
		w,
		"data: {\"error\":{\"type\":\"server_error\",\"message\":\"Stream interrupted\",\"code\":\"engine_error\"}}\n\n",
	)
}

func publicCompletion(body M, model string, stream bool) M {
	object := "chat.completion"
	if stream {
		object += ".chunk"
	}
	out := M{"id": body["id"], "object": object, "created": body["created"], "choices": body["choices"], "model": model}
	if body["usage"] != nil {
		out["usage"] = body["usage"]
	}
	return out
}

func validCompletion(m M) bool { return validCompletionFor(m, false) }

func hasImageParts(m M) bool {
	for _, raw := range list(m["messages"]) {
		for _, v := range list(obj(raw)["content"]) {
			if obj(v)["type"] == "image_url" {
				return true
			}
		}
	}
	return false
}
func embeddedPixels(part M) int64 {
	value := obj(part["image_url"])
	if len(part) != 2 || len(value) > 2 || len(value) == 2 && value["detail"] == nil {
		return -1
	}
	if value["detail"] != nil && value["detail"] != "auto" && value["detail"] != "high" && value["detail"] != "low" {
		return -1
	}
	prefix, data, ok := strings.Cut(str(value, "url"), ";base64,")
	if !ok || len(data) > 32<<20 {
		return -1
	}
	switch prefix {
	case "data:image/png", "data:image/jpeg", "data:image/jpg", "data:image/webp", "data:image/gif":
	default:
		return -1
	}
	raw, e := base64.StdEncoding.DecodeString(data)
	if e != nil {
		return -1
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(raw))
	if e != nil || prefix != "data:image/"+format && !(format == "jpeg" && prefix == "data:image/jpg") || cfg.Width < 1 ||
		cfg.Height < 1 ||
		cfg.Width > 32768 ||
		cfg.Height > 32768 {
		return -1
	}
	return int64(cfg.Width) * int64(cfg.Height)
}
func validCompletionFor(m M, allowImages bool) bool {
	var imageCount int
	var pixels int64
	if str(m, "model") == "" || len(list(m["messages"])) == 0 {
		return false
	}
	for key, v := range m {
		switch key {
		case "model", "messages", "user", "tool_choice":
		case "tools":
			if list(v) == nil {
				return false
			}
		case "stream_options":
			if _, ok := v.(M); !ok {
				return false
			}
			if x := obj(v)["include_usage"]; x != nil {
				if _, ok := x.(bool); !ok {
					return false
				}
			}
		case "response_format":
			switch str(obj(v), "type") {
			case "text", "json_object", "json_schema":
			default:
				return false
			}
		case "stop":
			if _, ok := v.(string); ok {
				continue
			}
			if v == nil {
				delete(m, key)
				continue
			}
			if list(v) == nil || len(list(v)) > 4 {
				return false
			}
			for _, stop := range list(v) {
				if _, ok := stop.(string); !ok {
					return false
				}
			}
		case "reasoning_effort":
			switch v {
			case "none", "minimal", "low", "medium", "high", "xhigh":
			default:
				return false
			}
		case "stream", "parallel_tool_calls", "enable_thinking":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "max_tokens", "max_completion_tokens":
			if num(m, key) <= 0 || num(m, key) > 1<<24 || float64(num(m, key)) != v {
				return false
			}
		case "temperature", "top_p", "presence_penalty", "frequency_penalty", "seed":
			n, ok := v.(float64)
			if !ok || key == "temperature" && (n < 0 || n > 2) || key == "top_p" && (n < 0 || n > 1) ||
				strings.HasSuffix(key, "_penalty") && (n < -2 || n > 2) {
				return false
			}
		case "n":
			if v != float64(1) {
				return false
			}
		default:
			return false
		}
	}
	for _, v := range list(m["messages"]) {
		msg := obj(v)
		switch str(msg, "role") {
		case "user", "assistant", "system", "developer", "tool":
		default:
			return false
		}
		for k := range msg {
			switch k {
			case "role", "content", "name", "tool_calls", "tool_call_id", "reasoning_content":
			default:
				return false
			}
		}
		if _, ok := msg["content"].(string); ok {
			continue
		}
		if msg["content"] == nil && len(list(msg["tool_calls"])) > 0 {
			continue
		}
		if len(list(msg["content"])) == 0 {
			return false
		}
		for _, v := range list(msg["content"]) {
			part := obj(v)
			if allowImages && part["type"] == "image_url" && msg["role"] == "user" {
				n := embeddedPixels(part)
				pixels += n
				imageCount++
				if n <= 0 || n > 24_000_000 || pixels > 48_000_000 || imageCount > 16 {
					return false
				}
				continue
			}
			if part["type"] != "text" || len(part) != 2 {
				return false
			}
			if _, ok := part["text"].(string); !ok {
				return false
			}
		}
	}
	return true
}
