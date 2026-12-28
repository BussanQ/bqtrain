package native

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestProviderMediaCatalog(t *testing.T) {
	var calls atomic.Int32
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer fixture-key" ||
				r.Header.Get("X-Extra") != "fixture" {
				t.Error("model listing lost its credentials")
			}
			fmt.Fprint(
				w,
				`{"data":[{"id":"vision","magpie_label":"Vision","modalities":{"input":["image","video"],"output":["text"]}}]}`,
			)
		case "/mcp/magpie/image":
			var msg M
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&msg) != nil || msg["method"] != "tools/list" ||
				r.Header.Get("Authorization") != "" || r.Header.Get("X-Extra") != "" {
				t.Error("unexpected MCP request or credentials")
			}
			if calls.Add(1) > 1 {
				http.Error(w, "private server detail", http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{"tools":[
				{"name":"generate_image","inputSchema":{"properties":{"model":{"enum":["demo/art"," demo/art ","",null,"demo/draw"]}}}},
				{"name":"generate_video","inputSchema":{"properties":{"model":{"type":"string"}}}},
				{"name":"generation_result","inputSchema":{"properties":{"model":{"enum":["wrong"]}}}}
			]}}`)
		default:
			t.Error("unexpected request", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer h.Close()
	c := connection{config: M{"base_url": h.URL + "/v1", "extra_headers": M{"X-Extra": "fixture"}}, key: "fixture-key"}
	if chat, err := c.models(t.Context()); err != nil || encode(chat) != `[{"id":"vision"}]` || calls.Load() != 0 {
		t.Fatal(chat, err)
	}
	catalog, err := c.providerCatalog(t.Context())
	if err != nil || encode(catalog["image_models"]) != `["demo/art","demo/draw"]` ||
		encode(catalog["video_models"]) != "[]" ||
		catalog["media_warning"] != nil {
		t.Fatal(catalog, err)
	}
	catalog, err = c.providerCatalog(t.Context())
	if err != nil || catalog["media_warning"] == nil || encode(catalog["models"]) != `[{"id":"vision"}]` {
		t.Fatal(catalog, err)
	}
}

func TestProviderMediaCapabilities(t *testing.T) {
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Error("unexpected discovery", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[
			{"id":"view","modalities":{"input":["image","video"],"output":["text"]}},
			{"id":"render","modalities":{"output":["image"]}},
			{"id":"motion","native_endpoints":["/v1/videos"]}
		]}`)
	}))
	defer h.Close()
	s := testService(t)
	cfg := M{"provider_type": "custom", "base_url": h.URL + "/v1", "include_media_models": true}
	catalog := mediaResponse(t, s, "POST", "/api/providers/models", cfg)
	if encode(catalog["image_models"]) != `["render"]` || encode(catalog["video_models"]) != `["motion"]` {
		t.Fatal(catalog)
	}
	cfg["display_name"] = "test"
	cfg["image_models"] = []string{" render ", "render"}
	cfg["available_video_models"] = catalog["video_models"]
	p := mediaResponse(t, s, "POST", "/api/providers/", cfg)
	path := "/api/providers/" + str(p, "id")
	mediaResponse(t, s, "PUT", path, M{"display_name": "updated"})
	mediaCall(t, s, "PUT", path, M{"video_models": []any{nil}}, 400)
	ps, err := s.mediaProviders()
	if err != nil || len(ps) != 1 || encode(ps[0]["image_models"]) != `["render"]` ||
		ps[0]["has_video_catalog"] != true ||
		encode(ps[0]["video_models"]) != "[]" {
		t.Fatal(ps, err)
	}
}
