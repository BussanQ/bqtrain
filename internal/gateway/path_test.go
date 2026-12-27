package gateway

import "testing"

func TestGatewayPaths(t *testing.T) {
	for _, p := range []string{"/api/inference/chat/completions", "/api/chat/threads/1?archived=1", "/v1/models", "/api/library/items/download?id=path%2Fitem", "/api/models/config/%2FUsers%2Ftest%2Fmodel", "/api/models/loras/%2Ftmp%2Fsample/base-model"} {
		if !ValidPath(p) {
			t.Errorf("should be accepted: %s", p)
		}
	}
	for _, p := range []string{"https://invalid.test/api/abc", "//invalid.test/api/models", "/api/%2E%2e/test", "/api/..%2ftest", "/api/./test", "/api/a\\b", "/api/%00", "/other", "/api/models/config/%2F..%2Ftest", "/api/models/config/https:%2F%2Fexample.org", "/api/models/config/%2F%2Fbad", "/api/chat//bad"} {
		if ValidPath(p) {
			t.Errorf("should be rejected: %s", p)
		}
	}
}
