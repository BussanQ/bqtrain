package gateway

import (
	"net/url"
	"strings"
)

func ValidPath(path string) bool {
	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || strings.ContainsAny(u.Path, "\\\r\n\x00") {
		return false
	}
	if !strings.HasPrefix(u.Path, "/api/") && !strings.HasPrefix(u.Path, "/v1/") {
		return false
	}
	// A {model_name:path} parameter can be an encoded absolute checkpoint
	// path. Allow its leading slash only on the model lookup routes.
	if strings.Contains(u.Path, "//") {
		ok := false
		for _, prefix := range []string{
			"/api/picker/chat-template/", "/api/models/config/", "/api/models/loras/", "/api/models/check-vision/",
			"/api/models/check-embedding/", "/api/inference/models/", "/v1/models/",
		} {
			if strings.HasPrefix(u.Path, prefix+"/") && !strings.Contains(u.Path[len(prefix):], "//") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == ".." || part == "." {
			return false
		}
	}
	return true
}
