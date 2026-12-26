package native

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Only the provider editor and media picker opt in. Chat sync, speech model
// discovery and connection tests keep their existing /models contract.
func (c connection) providerCatalog(ctx context.Context) (M, error) {
	items, err := c.modelEntries(ctx)
	if err != nil {
		return nil, err
	}
	images, videos := []string{}, []string{}
	add := func(ids *[]string, id string) {
		id = strings.TrimSpace(id)
		if id != "" && len(id) <= 1024 && !slices.Contains(*ids, id) {
			*ids = append(*ids, id)
		}
	}
	magpie := false
	for _, item := range items {
		row := obj(item)
		_, labeled := row["magpie_label"]
		magpie = magpie || labeled
		id := str(row, "id")
		// Accept output capabilities only. Vision inputs alone do not imply generation.
		output := list(obj(row["modalities"])["output"])
		endpoints := list(row["native_endpoints"])
		if slices.Contains(output, any("image")) || slices.Contains(endpoints, any("/v1/images/generations")) {
			add(&images, id)
		}
		if slices.Contains(output, any("video")) || slices.Contains(endpoints, any("/v1/videos")) {
			add(&videos, id)
		}
	}
	result := M{"models": modelIDs(items)}
	if magpie {
		tools, err := c.magpieMediaTools(ctx)
		if err != nil {
			result["media_warning"] = "无法读取 Magpie 的生图和视频模型，请检查媒体工具是否可用。"
		}
		for _, item := range tools {
			tool := obj(item)
			props := obj(obj(tool["inputSchema"])["properties"])
			for _, value := range list(obj(props["model"])["enum"]) {
				id, _ := value.(string)
				switch tool["name"] {
				case "generate_image":
					add(&images, id)
				case "generate_video":
					add(&videos, id)
				}
			}
		}
	}
	result["image_models"], result["video_models"] = images, videos
	return result, nil
}

func (c connection) localMagpieOrigin() *url.URL {
	u, err := url.Parse(str(c.config, "base_url"))
	if err != nil || (u.Path != "/v1" && u.Path != "") || (!c.mediaLoopback() && u.Hostname() != "localhost") {
		return nil
	}
	return u
}

// Magpie lists generation models in the model parameter of its MCP tools.
// This endpoint is outside the configured /v1 path. Never forward API keys
// or custom headers, follow redirects, or invoke a generation tool.
func (c connection) magpieMediaTools(ctx context.Context) ([]any, error) {
	u := c.localMagpieOrigin()
	if u == nil {
		return nil, nil
	}
	u.Path = "/mcp/magpie/image"
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := mediaLocalClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, badReply
	}
	data, err := c.mediaJSONResponse(res, 2<<20)
	tools := list(obj(data["result"])["tools"])
	if err != nil || tools == nil {
		return nil, badReply
	}
	return tools, nil
}
