package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// ChatGPT plan usage supports only the public Responses API. Build a
// fresh allowlisted request, independent of caller and preset parameters.
func planRequest(payload M) (M, error) {
	var data M
	if json.Unmarshal([]byte(encode(payload)), &data) != nil || len(list(data["input"])) == 0 {
		return nil, badReply
	}
	items := list(data["input"])
	for _, item := range items {
		block := obj(item)
		if block["role"] == "system" {
			block["role"] = "developer"
		}
		if block["type"] == "function_call" {
			block["namespace"] = "bqtrain"
		}
	}
	out := M{"input": items, "model": data["model"], "stream": true, "store": false}
	if reasoning := obj(data["reasoning"]); str(reasoning, "effort") != "" {
		out["reasoning"] = M{"effort": reasoning["effort"]}
	}
	if text := obj(data["text"]); text["format"] != nil {
		out["text"] = text
	}
	if tools := list(data["tools"]); len(tools) > 0 {
		for _, tool := range tools {
			if obj(tool)["type"] != "function" {
				return nil, unsupportedTools
			}
		}
		out["tools"] = []M{
			{
				"type":        "namespace",
				"name":        "bqtrain",
				"description": "Functions explicitly selected for this BQTrain chat.",
				"tools":       tools,
			},
		}
	}
	return out, nil
}

func (c connection) planResponse(ctx context.Context, path string, body M) (*http.Response, error) {
	if location(ctx).Remote || c.service == nil || c.key == "" || c.config["base_url"] != planBase ||
		c.config["api_type"] != "responses" {
		return nil, noAccess
	}
	var reader io.Reader
	method := "GET"
	if path == "/responses" && body != nil {
		if !providerOffers(c.config, str(body, "model")) {
			return nil, noAccess
		}
		payload, e := planRequest(body)
		if e != nil {
			return nil, e
		}
		reader = strings.NewReader(encode(payload))
		method = "POST"
	} else if path != "/models" || body != nil {
		return nil, noAccess
	}
	req, e := http.NewRequestWithContext(ctx, method, planBase+path, reader)
	if e != nil {
		return nil, noAccess
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
	}
	client := *c.service.accountClient()
	client.Timeout = 0
	res, e := client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接 ChatGPT，请检查网络和授权状态")
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		if res.StatusCode == 401 {
			return nil, signInRequired
		}
		if res.StatusCode == 429 {
			return nil, errors.New("ChatGPT 用量已达到限制，请在提供商设置中查看套餐用量")
		}
		return nil, providerHTTPError(res.StatusCode)
	}
	if path == "/responses" && body["stream"] != true {
		defer res.Body.Close()
		scan := bufio.NewScanner(io.LimitReader(res.Body, 32<<20))
		scan.Buffer(make([]byte, 65536), 16<<20)
		for scan.Scan() {
			line, ok := strings.CutPrefix(scan.Text(), "data:")
			if !ok {
				continue
			}
			var chunk M
			if json.Unmarshal([]byte(line), &chunk) != nil || strings.Contains(encode(chunk), c.key) {
				return nil, badReply
			}
			switch chunk["type"] {
			case "response.completed":
				final := obj(chunk["response"])
				if final["status"] != "completed" || final["error"] != nil {
					return nil, badReply
				}
				return &http.Response{
					StatusCode: 200,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(encode(final))),
				}, nil
			case "error", "response.incomplete", "response.failed":
				return nil, badReply
			}
		}
		return nil, badReply
	}
	return res, nil
}
