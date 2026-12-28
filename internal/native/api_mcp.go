package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"strings"

	"bqtrain/internal/hostenv"
)

// The MCP catalog is filtered by both host publication and the bearer scope.
type inferenceTool struct {
	name, description, endpoint string
	properties                  M
	required                    []string
}

var inferenceTools = append([]inferenceTool{
	{"list_models", "List the local models authorized for this client.", "/v1/models", M{}, []string{}},
	{"generate_text", "Send a text prompt to one of the loaded chat models.", "/v1/chat/completions", M{
		"model":      M{"type": "string", "minLength": 1},
		"prompt":     M{"type": "string", "minLength": 1, "maxLength": 65536},
		"max_tokens": M{"type": "integer", "minimum": 1, "maximum": 4096},
	}, []string{"model", "prompt"}},
	{"embed_text", "Encode text with a loaded local embedding model.", "/v1/embeddings", M{
		"model": M{"type": "string", "minLength": 1},
		"input": M{"type": "string", "minLength": 1, "maxLength": 32768},
	}, []string{"model", "input"}},
}, operationTools()...)

func (s *Service) mcpAccess(r *http.Request, m M) (M, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case "GET":
	case "PUT":
		enabled, ok := m["enabled"].(bool)
		if !ok {
			return nil, errors.New("请指定 MCP 服务状态")
		}
		if !enabled {
			s.publishedTools = nil
			break
		}
		if s.public == nil {
			return nil, errors.New("请先在推理与资源中开启本机 API")
		}
		selected := obj(m["tool_states"])
		next := map[string]bool{}
		for _, tool := range inferenceTools {
			if selected[tool.name] == true {
				next[tool.name] = true
			}
		}
		if len(next) == 0 {
			return nil, errors.New("请至少选择一个工具")
		}
		s.publishedTools = next
	default:
		return nil, pass
	}
	url := ""
	if s.public != nil {
		url = "http://" + s.public.Addr + "/mcp"
	}
	tools := []M{}
	for _, tool := range inferenceTools {
		tools = append(
			tools,
			M{
				"name":        tool.name,
				"enabled":     s.publishedTools[tool.name],
				"description": tool.description,
				"full":        !inferenceOnly(tool.name),
			},
		)
	}
	return M{"enabled": s.publishedTools != nil, "url": url, "tools": tools}, nil
}

type mcpMessage struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  M               `json:"params"`
}

func (s *Service) serveMCP(w http.ResponseWriter, r *http.Request, grant apiGrant) {
	s.mu.Lock()
	enabled := maps.Clone(s.publishedTools)
	s.mu.Unlock()
	if len(enabled) == 0 {
		http.NotFound(w, r)
		return
	}
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if e != nil {
		w.WriteHeader(413)
		return
	}
	raw = bytes.TrimSpace(raw)
	batch := len(raw) > 0 && raw[0] == '['
	var calls []mcpMessage
	if batch {
		e = json.Unmarshal(raw, &calls)
	} else {
		calls = make([]mcpMessage, 1)
		e = json.Unmarshal(raw, &calls[0])
	}
	if e != nil || len(calls) == 0 || len(calls) > 16 {
		respond(w, 400, M{"jsonrpc": "2.0", "id": nil, "error": M{"code": -32600, "message": "Invalid request"}})
		return
	}
	var replies []M
	for _, call := range calls {
		if r.Context().Err() != nil {
			return
		}
		if call.ID == nil && call.Version == "2.0" && strings.HasPrefix(call.Method, "notifications/") {
			continue
		}
		result := M{"jsonrpc": "2.0", "id": call.ID}
		bad := func(code int, message string) { result["error"] = M{"code": code, "message": message} }
		switch {
		case call.Version != "2.0" || len(call.ID) == 0 || !strings.ContainsRune(`"0123456789-`, rune(call.ID[0])):
			result["id"] = nil
			bad(-32600, "Invalid request")
		case call.Method == "initialize":
			result["result"] = M{
				"protocolVersion": mcpVersion,
				"capabilities":    M{"tools": M{}},
				"serverInfo":      M{"name": "BQTrain", "version": hostenv.AppVersion},
			}
		case call.Method == "ping":
			result["result"] = M{}
		case call.Method == "tools/list":
			tools := []M{}
			for _, tool := range inferenceTools {
				if enabled[tool.name] && (inferenceOnly(tool.name) || grant.full) {
					schema := M{
						"type":                 "object",
						"properties":           tool.properties,
						"required":             tool.required,
						"additionalProperties": false,
					}
					tools = append(tools, M{"name": tool.name, "description": tool.description, "inputSchema": schema})
				}
			}
			result["result"] = M{"tools": tools}
		case call.Method == "tools/call":
			name := str(call.Params, "name")
			if !enabled[name] || !inferenceOnly(name) && !grant.full {
				bad(-32602, "Unknown or disabled tool")
				break
			}
			output, failed := s.callInferenceTool(r, grant, name, obj(call.Params["arguments"]))
			result["result"] = M{"content": []M{{"type": "text", "text": output}}, "isError": failed}
		default:
			bad(-32601, "Method not found")
		}
		replies = append(replies, result)
	}
	if len(replies) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if batch {
		respond(w, 200, replies)
	} else {
		respond(w, 200, replies[0])
	}
}

// In-process, non-streaming requests share the exact same authorization,
// concurrency limits, validation and usage accounting as the HTTP API.
type capturedReply struct {
	bytes.Buffer
	header http.Header
	status int
}

func (c *capturedReply) Header() http.Header  { return c.header }
func (c *capturedReply) WriteHeader(code int) { c.status = code }
func (s *Service) callInferenceTool(r *http.Request, g apiGrant, name string, args M) (string, bool) {
	req := r.Clone(r.Context())
	var tool inferenceTool
	for _, candidate := range inferenceTools {
		if name == candidate.name {
			tool = candidate
			break
		}
	}
	if tool.endpoint == "" {
		return "Unknown tool", true
	}
	for k := range args {
		if tool.properties[k] == nil {
			return "Unsupported argument", true
		}
	}
	for _, key := range tool.required {
		if args[key] == nil {
			return "Missing " + key, true
		}
	}
	if tool.endpoint == "action" {
		if !g.full {
			return "Insufficient access", true
		}
		return s.controlTool(r, name, args)
	}
	req.URL.Path = tool.endpoint
	payload := M{"model": str(args, "model")}
	switch name {
	case "list_models":
		req.Method = "GET"
	case "generate_text":
		prompt := str(args, "prompt")
		limit := 512
		if args["max_tokens"] != nil {
			limit = num(args, "max_tokens")
			if args["max_tokens"] != float64(limit) || limit < 1 || limit > 4096 {
				return "Invalid max_tokens", true
			}
		}
		if strings.TrimSpace(prompt) == "" || len([]rune(prompt)) > 65536 {
			return "Invalid prompt", true
		}
		payload["max_tokens"], payload["messages"] = limit, []M{{"role": "user", "content": prompt}}
	case "embed_text":
		payload["input"] = str(args, "input")
	case "system_one":
		payload = args
	}
	req.Body = io.NopCloser(strings.NewReader(encode(payload)))
	output := &capturedReply{header: http.Header{}}
	s.serveAPI(output, req, g)
	if output.status != 200 {
		return output.String(), true
	}
	if name == "generate_text" {
		var reply M
		if json.Unmarshal(output.Bytes(), &reply) != nil || len(list(reply["choices"])) == 0 {
			return "Invalid model response", true
		}
		return str(obj(obj(list(reply["choices"])[0])["message"]), "content"), false
	}
	return output.String(), false
}
