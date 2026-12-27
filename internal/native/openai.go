package native

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// No checkpoint paths, process aliases, history, tool execution or desktop
// capabilities cross this listener. Named inference keys are stored only as digests.
func (srv *server) publicID() string {
	sum := sha256.Sum256([]byte(srv.file))
	return fmt.Sprintf("%s-%x", strings.TrimSuffix(filepath.Base(srv.displayName()), ".gguf"), sum[:6])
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
	h := &http.Server{Addr: ln.Addr().String(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 31 * time.Minute, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16384}
	h.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		got := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if r.Host != h.Addr || r.Header.Get("Origin") != "" || len(r.Header.Values("Authorization")) != 1 || s.OwnerActive != nil && !s.OwnerActive() {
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
		if subtle.ConstantTimeCompare(got[:], digest[:]) != 1 {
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
	aliases := obj(s.get("bq_model_aliases", nil))
	publicName := func(srv *server) string {
		id := srv.publicID()
		if alias := str(aliases, id); alias != "" {
			return alias
		}
		return id
	}
	switch r.URL.Path {
	case "/v1/models":
		if r.Method != "GET" {
			apiError(w, 405, "method_not_allowed", "Use GET")
			return
		}
		rows := []M{}
		s.mu.Lock()
		for _, srv := range s.models {
			if srv.stopping || !grant.allows(srv.publicID()) {
				continue
			}
			rows = append(rows, M{"id": publicName(srv), "object": "model", "created": 0, "owned_by": "bqtrain", "context_length": srv.ctx, "max_context_length": srv.ctx, "context_estimated": srv.contextEstimated, "capabilities": M{"vision": false, "tools": srv.tools}})
		}
		s.mu.Unlock()
		if id := s.encoderID(); id != "" && grant.allows(id) {
			rows = append(rows, M{"id": id, "object": "model", "created": 0, "owned_by": "bqtrain", "capabilities": M{"embeddings": true}})
		}
		respond(w, 200, M{"object": "list", "data": rows})
		return
	case "/v1/embeddings":
		s.embeddingAPI(w, r, grant)
		return
	case "/v1/chat/completions":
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
	if json.Unmarshal(raw, &m) != nil || !validCompletion(m) {
		apiError(w, 400, "invalid_request", "Expected model, text messages and supported chat parameters")
		return
	}
	model := str(m, "model")
	s.mu.Lock()
	var srv *server
	for _, v := range s.models {
		if !v.stopping && grant.allows(v.publicID()) && (model == v.publicID() || model == publicName(v)) {
			srv = v
			break
		}
	}
	if srv == nil {
		s.mu.Unlock()
		apiError(w, 404, "model_not_found", "Model is not loaded")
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
	s.active[id] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	defer s.releaseGeneration(id)
	finish := s.trackRequest(id, r.URL.Path, model, true)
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
		if _, err := fmt.Fprintf(w, "data: %s\n\n", encode(publicCompletion(chunk, model, true))); err != nil || ctl.Flush() != nil {
			return
		}
	}
	fmt.Fprint(w, "data: {\"error\":{\"type\":\"server_error\",\"message\":\"Stream interrupted\",\"code\":\"engine_error\"}}\n\n")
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

func validCompletion(m M) bool {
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
		case "stream", "parallel_tool_calls":
			if _, ok := v.(bool); !ok {
				return false
			}
		case "max_tokens", "max_completion_tokens":
			if num(m, key) <= 0 || num(m, key) > 1<<24 || float64(num(m, key)) != v {
				return false
			}
		case "temperature", "top_p", "presence_penalty", "frequency_penalty", "seed":
			n, ok := v.(float64)
			if !ok || key == "temperature" && (n < 0 || n > 2) || key == "top_p" && (n < 0 || n > 1) || strings.HasSuffix(key, "_penalty") && (n < -2 || n > 2) {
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
