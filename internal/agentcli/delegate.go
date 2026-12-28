package agentcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// RunTool is the stdio helper registered for a parent client's delegation
// mode. It has no access to a workspace, tools or local files. Only the
// explicit text arguments supplied by the client reach the chosen model.
func RunTool(ctx context.Context, input io.Reader, output io.Writer) error {
	target := Target{Base: os.Getenv(clientURL), Key: os.Getenv(clientToken), Model: os.Getenv(clientModel)}
	if base, err := NormalizeEndpoint(target.Base); err != nil || base != target.Base ||
		!strings.HasPrefix(base, "http://127.0.0.1:") ||
		target.Model == "" ||
		target.Key == "" {
		return errors.New("此助手入口需要由已启动的 BQTrain 客户端调用")
	}
	return serveDelegate(ctx, input, output, target)
}
func serveDelegate(ctx context.Context, input io.Reader, output io.Writer, target Target) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 8192), 1<<20)
	enc := json.NewEncoder(output)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var req object
		if json.Unmarshal(scanner.Bytes(), &req) != nil || req["jsonrpc"] != "2.0" {
			return errors.New("无效 MCP 请求")
		}
		if req["id"] == nil {
			continue
		}
		resp := object{"jsonrpc": "2.0", "id": req["id"]}
		params := dict(req["params"])
		switch req["method"] {
		case "initialize":
			version := value(params, "protocolVersion")
			switch version {
			case "2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05":
			default:
				version = "2025-03-26"
			}
			resp["result"] = object{
				"protocolVersion": version,
				"capabilities":    object{"tools": object{}},
				"serverInfo":      object{"name": "BQTrain", "version": "0.4"},
			}
		case "ping":
			resp["result"] = object{}
		case "tools/list":
			schema := object{
				"type": "object",
				"properties": object{
					"question": object{"type": "string", "minLength": 1, "maxLength": 32768},
					"context":  object{"type": "string", "maxLength": 262144},
				},
				"required":             []string{"question"},
				"additionalProperties": false,
			}
			resp["result"] = object{
				"tools": []object{
					{
						"name":        "ask_local_model",
						"description": "Send a self-contained question and optional text to the selected model. This tool cannot open files or run code.",
						"inputSchema": schema,
						"annotations": object{"readOnlyHint": true},
					},
				},
			}
		case "tools/call":
			result, e := target.delegate(ctx, params)
			if e != nil {
				result = e.Error()
			}
			resp["result"] = object{"isError": e != nil, "content": []object{{"type": "text", "text": result}}}
		default:
			resp["error"] = object{"code": -32601, "message": "Method not found"}
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}
func (t Target) delegate(ctx context.Context, params object) (string, error) {
	args := dict(params["arguments"])
	prompt, contextText := value(args, "question"), value(args, "context")
	if params["name"] != "ask_local_model" || strings.TrimSpace(prompt) == "" || len(prompt) > 32768 ||
		len(contextText) > 262144 {
		return "", errors.New("请检查委派工具名称和输入长度")
	}
	for k, v := range args {
		if _, ok := v.(string); !ok || k != "question" && k != "context" {
			return "", errors.New("委派工具只接受问题和文本上下文")
		}
	}
	if contextText != "" {
		prompt += "\n\nContext:\n" + contextText
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	body := object{"model": t.Model, "messages": []object{{"role": "user", "content": prompt}}, "stream": false}
	res, e := t.request(ctx, "/chat/completions", body)
	if e != nil {
		return "", e
	}
	defer res.Body.Close()
	var response object
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&response) != nil ||
		len(array(response["choices"])) != 1 {
		return "", errors.New("模型未完成请求，请检查接口和上下文长度")
	}
	result := value(dict(dict(array(response["choices"])[0])["message"]), "content")
	if result == "" {
		return "", errors.New("未收到文本回复")
	}
	return result, nil
}
