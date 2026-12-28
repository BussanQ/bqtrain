package native

import (
	"net/http/httptest"
	"testing"
)

func TestBrowserLinkControls(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	before := s.browserDefaults()
	updated := obj(agentAPI(t, s, "POST", "browser/data", M{"action": "links", "links": "panel"}, 200)["options"])
	if updated["links"] != "panel" || updated["agent"] != before["agent"] || updated["search"] != before["search"] {
		t.Fatal(updated)
	}
	agentAPI(t, s, "POST", "browser/data", M{"action": "links", "links": "untrusted"}, 400)
	agentAPI(t, s, "POST", "browser/save-link", M{"url": "https://example.org"}, 400)
	agentAPI(t, s, "POST", "browser/save-link", M{"url": "file:///tmp/test", "confirmed": true}, 400)
	r := WithClientLocation(httptest.NewRequest("POST", "/", nil), false, true)
	if _, e := s.savePublicLink(httptest.NewRecorder(), r, M{"url": "https://example.org", "confirmed": true}); e != noAccess {
		t.Fatal(e)
	}
}
