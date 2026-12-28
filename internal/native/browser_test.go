package native

import (
	"strings"
	"testing"
)

func TestBrowserPreferencesAndScope(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	grant := M{"enabled_tools": []any{"browser"}}
	if _, e := desktopTools(s.db, grant, false); e == nil {
		t.Fatal("disabled browser exposed")
	}
	settings := M{"action": "settings", "options": M{"agent": true, "links": "panel", "search": "bing", "history": true}}
	agentAPI(t, s, "POST", "browser/data", settings, 400)
	settings["confirm"] = true
	agentAPI(t, s, "POST", "browser/data", settings, 200)
	tools, e := desktopTools(s.db, grant, false)
	if e != nil || tools["browser"].allow ||
		!validArgument(tools["browser"].schema, M{"action": "open", "url": "https://example.org"}, 0) {
		t.Fatal(tools, e)
	}
	if _, e := desktopTools(s.db, grant, true); e == nil {
		t.Fatal("background browser allowed")
	}
	if _, _, e = s.invokeBrowser(t.Context(), M{"action": "inspect", "id": "some-tab"}, 1024); e == nil {
		t.Fatal("inspection without a URL")
	}
	if _, _, e = s.invokeBrowser(t.Context(), M{"action": "grant", "url": "http://localhost"}, 1024); e == nil {
		t.Fatal("agent private access")
	}
	doc := `<dl><dt><a href="https://example.org/?token=secret&amp;part=1#state">Sample</a></dt><dt><a href="file:///private/path">invalid</a></dt></dl>`
	view := agentAPI(t, s, "POST", "browser/data", M{"action": "import", "html": doc, "folder": "test"}, 200)
	if len(list(view["entries"])) != 1 || strings.Contains(encode(view["entries"]), "secret") ||
		strings.Contains(encode(view["entries"]), "state") {
		t.Fatal(view)
	}
	agentAPI(t, s, "POST", "browser/data", M{"action": "clear", "kind": "bookmark", "confirm": true}, 200)
	if len(list(agentAPI(t, s, "GET", "browser/data", nil, 200)["entries"])) != 0 {
		t.Fatal("bookmarks remain")
	}
	agentAPI(t, s, "POST", "browser/preview", M{"action": "open", "language": "html", "source": "<div>test</div>"}, 400)
}
