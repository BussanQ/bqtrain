package hostenv

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func updateFixture(desktop bool, raw []byte) ApplicationRelease {
	name, _, _ := applicationNames(desktop, runtime.GOOS, runtime.GOARCH)
	return ApplicationRelease{
		Tag:   "v8.9.0",
		Newer: true,
		assets: []applicationAsset{
			{
				Name:     name,
				State:    "uploaded",
				Size:     int64(len(raw)),
				Digest:   fmt.Sprintf("sha256:%x", sha256.Sum256(raw)),
				Download: Repository + "/releases/download/v8.9.0/" + name,
			},
		},
	}
}
func samplePackage(t *testing.T, data []byte) fixtureRelease {
	return func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "github.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("wrong update request")
		}
		return &http.Response{
			StatusCode:    200,
			Header:        http.Header{},
			Body:          io.NopCloser(bytes.NewReader(data)),
			ContentLength: int64(len(data)),
		}, nil
	}
}
func TestUpdateSelection(t *testing.T) {
	for _, desktop := range []bool{true, false} {
		r := updateFixture(desktop, []byte("fixture"))
		if r.Package(desktop) == nil || r.Package(!desktop) != nil {
			t.Fatal("wrong component")
		}
		for _, mutate := range []func(*applicationAsset){
			func(a *applicationAsset) { a.State = "new" }, func(a *applicationAsset) { a.Digest = "" }, func(a *applicationAsset) { a.Size = -1 },
			func(a *applicationAsset) { a.Download = "https://example.invalid/anything" }, func(a *applicationAsset) { a.Name = "../fake.zip" },
		} {
			sample := updateFixture(desktop, []byte("x"))
			mutate(&sample.assets[0])
			if sample.Package(desktop) != nil {
				t.Fatal("unchecked asset")
			}
		}
		r.assets = append(r.assets, r.assets[0])
		if r.Package(desktop) != nil {
			t.Fatal("ambiguous assets")
		}
	}
	for _, raw := range []string{"http://github.com/", "https://example.invalid/", "https://x@release-assets.githubusercontent.com/", "https://github.com/unrelated"} {
		u, _ := url.Parse(raw)
		if applicationURL(u) {
			t.Fatal(raw)
		}
	}
}
func TestApplicationUpdateBoundaries(t *testing.T) {
	root := t.TempDir()
	body := []byte("raw payload")
	p := updateFixture(false, body).Package(false)
	if _, e := p.install(t.Context(), root, nil, samplePackage(t, []byte("bad payload"))); e != badDigest {
		t.Fatal(e)
	}
	if _, e := p.install(t.Context(), root, nil, samplePackage(t, body)); e != badApplication {
		t.Fatal(e)
	}
	_, prefix, binary := applicationNames(false, runtime.GOOS, runtime.GOARCH)
	for _, bad := range []string{prefix + "/../extra", prefix + "/link", prefix + "/docs/bad.exe", binary, "/absolute", prefix + "/docs/bad:stream.md"} {
		var archive bytes.Buffer
		writer := zip.NewWriter(&archive)
		for _, name := range []string{binary, bad} {
			entry := &zip.FileHeader{Name: name}
			if strings.HasSuffix(name, "/link") {
				entry.SetMode(os.ModeSymlink | 0700)
			}
			f, e := writer.CreateHeader(entry)
			if e != nil {
				t.Fatal(e)
			}
			_, _ = f.Write(body)
		}
		writer.Close()
		raw := archive.Bytes()
		if _, e := updateFixture(false, raw).Package(false).install(t.Context(), root, nil, samplePackage(t, raw)); e == nil {
			t.Fatal(bad)
		}
	}
	if entries, e := os.ReadDir(filepath.Join(root, "updates")); e != nil || len(entries) > 0 {
		t.Fatal("abandoned update files", e)
	}
}
func TestPackagedApplicationUpdate(t *testing.T) {
	src := os.Getenv("BQTRAIN_TEST_RELEASES")
	if src == "" {
		t.Skip("set BQTRAIN_TEST_RELEASES to a local distribution folder")
	}
	for _, desktop := range []bool{true, false} {
		name, _, _ := applicationNames(desktop, runtime.GOOS, runtime.GOARCH)
		raw, e := os.ReadFile(filepath.Join(src, name))
		if e != nil {
			t.Fatal(e)
		}
		p := updateFixture(desktop, raw).Package(desktop)
		if p == nil {
			t.Fatal(name)
		}
		dest := t.TempDir()
		phases := []string{}
		installation, e := p.install(
			t.Context(),
			dest,
			func(v string, _, _ int64) { phases = append(phases, v) },
			samplePackage(t, raw),
		)
		if e != nil {
			t.Fatal(name, e)
		}
		if !slices.Equal(slices.Compact(phases), []string{"downloading", "verifying", "installing"}) {
			t.Fatal(phases)
		}
		if e = installation.Verify(t.Context()); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(installation.Executable, []byte("changed"), 0700); e != nil {
			t.Fatal(e)
		}
		if installation.Verify(t.Context()) == nil {
			t.Fatal("changed executable")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, e = p.install(ctx, dest, nil, samplePackage(t, raw)); e == nil {
			t.Fatal("cancelled")
		}
	}
}
