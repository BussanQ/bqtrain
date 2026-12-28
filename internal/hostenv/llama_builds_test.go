package hostenv

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestLlamaBuildCatalog(t *testing.T) {
	makeRelease := func(tag string, names ...string) Release {
		v := Release{Tag: tag}
		for _, n := range names {
			v.Assets = append(
				v.Assets,
				Asset{
					Name:   n,
					Size:   19,
					Digest: "sha256:" + strings.Repeat("a", 64),
					URL:    releaseBase(v.Channel()) + "/download/" + tag + "/" + n,
				},
			)
		}
		return v
	}
	release := makeRelease(
		"b13733",
		"llama-b13733-bin-ubuntu-x64.tar.gz",
		"llama-b13733-bin-ubuntu-cuda-12.8-x64.tar.gz",
		"cudart-llama-b13733-bin-ubuntu-cuda-12.8-x64.tar.gz",
		"llama-b13733-bin-ubuntu-vulkan-arm64.tar.gz",
		"llama-b13733-bin-win-cuda-13.5-x64.zip",
		"cudart-llama-bin-win-cuda-13.5-x64.zip",
		"llama-b13733-bin-macos-arm64.tar.gz",
		"llama-b13733-bin-win-rocm-10.0-x64.zip",
	)
	for _, tc := range []struct {
		os, arch, want, device, id string
		count                      int64
	}{
		{"linux", "amd64", "auto", "cuda", "cuda-12.8", 38},
		{"linux", "amd64", "auto", "cpu", "cpu", 19},
		{"linux", "arm64", "vulkan", "cpu", "vulkan", 19},
		{"windows", "amd64", "cuda", "cuda", "cuda-13.5", 38},
		{"windows", "amd64", "auto", "rocm", "rocm-10.0", 19},
		{"darwin", "arm64", "auto", "mlx", "metal", 19},
	} {
		b, ok := ChooseLlamaBuild(release.builds(tc.os, tc.arch), tc.want, tc.device)
		if !ok || b.ID != tc.id || release.WithBuild(b).Size() != tc.count {
			t.Fatal(tc, b)
		}
	}
	release.Assets[2].URL = "https://wrong.invalid/test"
	release.Assets[5].Digest = ""
	for _, platform := range []string{"windows", "linux"} {
		if _, ok := ChooseLlamaBuild(release.builds(platform, "amd64"), "cuda", ""); ok {
			t.Fatal("published an unverified dependency")
		}
	}
	opt := makeRelease(
		"b13683-mix-c46bd51",
		"app-b13683-mix-c46bd51-linux-x64-rocm-gfx110X.tar.gz",
		"app-b13683-mix-c46bd51-linux-x64-cuda13-portable.tar.gz",
		"app-b13683-mix-c46bd51-linux-x64-unknown.tar.gz",
	)
	if a := opt.builds("linux", "amd64"); len(a) != 2 || a[0].ID != "cuda13-portable" || a[1].ID != "rocm-gfx110X" {
		t.Fatal(a)
	}
}

// Both archives and the version command are fixtures. No GPU runtime,
// system llama.cpp or public network connection is involved.
func TestLlamaPairAndRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell version fixture")
	}
	root := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	dir := filepath.Join(root, "llama.cpp")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	shell := []byte("#!/bin/sh\necho 'version: 12345 (fixture)'\n")
	if err := os.WriteFile(filepath.Join(dir, llamaBinary()), shell, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".bq-version"), []byte("b12000"), 0600); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{}
	for name, body := range map[string][]byte{llamaBinary(): shell, "libdummy.so": []byte("library")} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		w := tar.NewWriter(gz)
		if e := w.WriteHeader(&tar.Header{Name: "test/" + name, Mode: 0700, Size: int64(len(body))}); e != nil {
			t.Fatal(e)
		}
		w.Write(body)
		w.Close()
		gz.Close()
		files["/"+name] = b.Bytes()
	}
	mirror := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(files[r.URL.Path]) }),
	)
	defer mirror.Close()
	asset := func(name string) Asset {
		b := files["/"+name]
		return Asset{
			Name:   name + ".tar.gz",
			URL:    mirror.URL + "/" + name,
			Size:   int64(len(b)),
			Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(b)),
		}
	}
	v := Release{
		Tag:        "b12345",
		Backend:    "cuda-12.8",
		Asset:      asset(llamaBinary()),
		Companions: []Asset{asset("libdummy.so")},
	}
	digest := v.Companions[0].Digest
	v.Companions[0].Digest = "sha256:" + strings.Repeat("0", 64)
	if err := Deploy(t.Context(), root, v, true, func(string) {}); err == nil {
		t.Fatal("broken auxiliary archive accepted")
	}
	if d, _ := LlamaDir(root, Config{}); d != dir {
		t.Fatal("changed active installation")
	}
	v.Companions[0].Digest = digest
	var last int64
	if err := DeployWithProgress(t.Context(), root, v, true, func(string) {}, func(n, total int64) {
		if n < last || n > total {
			t.Fatal(n, total)
		}
		last = n
	}); err != nil {
		t.Fatal(err)
	}
	current, _ := LlamaDir(root, Config{})
	if current == dir || LlamaBackend(current) != v.Backend || last != v.Size() {
		t.Fatal(current, last)
	}
	old := PreviousLlama(root)
	if old == nil || old.Tag != "b12000" {
		t.Fatal(old)
	}
	if err := RollbackLlama(t.Context(), root, "../bogus"); err == nil {
		t.Fatal("foreign path accepted")
	}
	if err := RollbackLlama(t.Context(), root, old.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := LlamaDir(root, Config{}); d != dir || PreviousLlama(root).Tag != v.Tag {
		t.Fatal("rollback or redo failed")
	}
}
