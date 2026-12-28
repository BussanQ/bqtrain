package native

import (
	"net/url"
	"strings"
	"testing"
)

func TestFetchSpec(t *testing.T) {
	s := testService(t)
	m := M{"enabled_tools": []any{"web_fetch"}}
	tools, e := desktopTools(s.db, m, false)
	if e != nil {
		t.Fatal(e)
	}
	spec := tools["web_fetch"]
	if spec.allow || spec.accepts(M{"url": "file:///tmp"}) || !spec.accepts(M{"url": "https://example.org"}) {
		t.Fatal(spec)
	}
	if _, e := desktopTools(s.db, m, true); e == nil {
		t.Fatal("unattended tool")
	}
	address, _ := url.Parse("https://example.org/")
	text := []byte("<script>ignore()</script><style>body{}</style><h1>示例</h1><p>测试</p>" + strings.Repeat("页面内容", 500))
	result, refs, e := fetchResult(t.Context(), address, text, true, 300)
	if e != nil || len(result) > 300 || len(refs) != 1 || refs[0]["url"] != address.String() ||
		!strings.Contains(result, "示例") ||
		strings.Contains(result, "ignore") ||
		strings.Contains(result, "body") {
		t.Fatal(result, e)
	}
}
