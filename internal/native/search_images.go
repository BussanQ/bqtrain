package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	webview "bqtrain/internal/browse"
)

// Thumbnail data belongs to the citation card. Never add it or the
// temporary download URL to the model's tool result or a later replay.
func searchResults(ctx context.Context, refs []M, budget int) (string, []M, error) {
	sources := map[string]string{}
	for _, v := range refs {
		sources[str(v, "chunkId")] = str(v, "_thumbnail")
		delete(v, "_thumbnail")
	}
	refs = boundedRefs(refs, budget)
	text := encode(refs)
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for _, v := range refs {
		raw := sources[str(v, "chunkId")]
		if raw == "" {
			continue
		}
		wg.Go(func() {
			if thumb := searchThumbnail(ctx, raw); thumb != "" {
				v["thumbnail"] = thumb
			}
		})
	}
	wg.Wait()
	return text, refs, nil
}
func searchThumbnail(ctx context.Context, raw string) string {
	const maxBytes = 2 << 20
	var data []byte
	var e error
	if strings.HasPrefix(raw, "data:image/") {
		data, e = mediaBase64(raw, maxBytes)
	} else {
		u, parseErr := webview.Address(raw)
		if parseErr != nil {
			return ""
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return ""
		}
		// Never use the SearXNG client, credentials, redirects or a system proxy.
		client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DialContext: webview.DialPublic, DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		req.Header.Set("Accept", "image/png,image/webp,image/jpeg,image/gif")
		res, err := client.Do(req)
		if err != nil {
			return ""
		}
		defer res.Body.Close()
		if res.StatusCode != 200 || res.ContentLength > maxBytes {
			return ""
		}
		data, e = io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	}
	if e != nil || len(data) == 0 || len(data) > maxBytes {
		return ""
	}
	info, _, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || info.Width < 1 || info.Height < 1 || info.Width > 4096 || info.Height > 4096 ||
		info.Width*info.Height > 4<<20 {
		return ""
	}
	b, e := mediaThumb(bytes.NewReader(data), 256)
	if e != nil || len(b) > 96<<10 {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(b)
}
