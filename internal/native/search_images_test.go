package native

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSearchCitationImages(t *testing.T) {
	fixture := "data:image/png;base64," + base64.StdEncoding.EncodeToString(mediaFixture(t))
	var contacted, withImages atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search" {
			contacted.Store(true)
			return
		}
		withImages.Store(strings.Contains(r.URL.Query().Get("categories"), "images"))
		fmt.Fprint(w, encode(M{"results": []M{
			{"title": "local sample", "content": "snippet", "url": "https://example.invalid/a", "thumbnail": fixture},
			{
				"title":   "blocked",
				"content": "two",
				"url":     "https://example.invalid/b",
				"img_src": "http://" + r.Host + "/private",
			},
		}}))
	}))
	defer server.Close()
	s := testService(t)
	s.cfg.Tools = true
	for _, on := range []bool{false, true} {
		cfg := agentAPI(
			t,
			s,
			"PUT",
			"settings/web-search",
			M{"url": server.URL + "/search", "is_enabled": true, "images_enabled": on},
			200,
		)
		if cfg["images_enabled"] != on {
			t.Fatal(cfg)
		}
		model, refs, e := s.invoke(
			t.Context(),
			toolSpec{source: "search", revision: str(cfg, "updated_at")},
			M{"query": "example"},
			M{},
			2000,
		)
		if e != nil || len(refs) != 2 || !strings.Contains(model, "snippet") || strings.Contains(model, "thumbnail") ||
			strings.Contains(model, "base64") ||
			strings.Contains(model, server.URL) {
			t.Fatal(e, model)
		}
		if withImages.Load() != on || strings.HasPrefix(str(refs[0], "thumbnail"), "data:image/jpeg;base64,") != on ||
			refs[1]["thumbnail"] != nil ||
			contacted.Load() {
			t.Fatal("unexpected thumbnail handling")
		}
	}
}
