package hostenv

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fixtureRelease func(*http.Request) (*http.Response, error)

func (f fixtureRelease) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestIndependentVersionReport(t *testing.T) {
	if !newerThan("v1.10.0", "1.9.0") || newerThan("v0.4.0", "0.4.0") || newerThan("v0.40.0-beta", "0.3.0") {
		t.Fatal("release ordering")
	}
	dir := t.TempDir()
	for _, name := range []string{"lib/python3.13/site-packages/unsloth-1.2.3.dist-info", "Lib/site-packages/torch-2.6.0+cpu.dist-info", "lib/python3.13/site-packages/secret-1.2.dist-info"} {
		if e := os.MkdirAll(filepath.Join(dir, name), 0700); e != nil {
			t.Fatal(e)
		}
	}
	versions := PackageVersions(filepath.Join(dir, "bin", "python"))
	if len(versions) != 2 || versions["torch"] != "2.6.0+cpu" || versions["unsloth"] != "1.2.3" {
		t.Fatal(versions)
	}
	for _, tc := range []struct {
		status int
		data   string
		fail   bool
	}{
		{200, `{"tag_name":"v2.10.0","body":"ok","html_url":"https://example.invalid/"}`, false},
		{200, `{"tag_name":"../invalid"}`, true},
		{200, `{"tag_name":"v10.0.0","draft":true}`, true},
		{404, "", false}, {500, "", true},
	} {
		response, e := currentRelease(t.Context(), fixtureRelease(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "api.github.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("unexpected release request")
			}
			return &http.Response{
				StatusCode: tc.status,
				Body:       io.NopCloser(strings.NewReader(tc.data)),
				Header:     http.Header{},
			}, nil
		}))
		if (e != nil) != tc.fail || !strings.HasPrefix(response.URL, Repository+"/releases") ||
			tc.status == 200 && !tc.fail && !response.Newer {
			t.Fatal(response, e)
		}
	}
}
