package studio

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLlamaSelection(t *testing.T) {
	root, home, selected := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	t.Setenv("USERPROFILE", home)
	shared, private := filepath.Join(home, ".unsloth", "llama.cpp"), filepath.Join(root, "llama.cpp")
	binary := func(dir string) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, llamaBinary()), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	check := func(cfg Config, want, kind string) {
		dir, source := LlamaDir(root, cfg)
		if dir != want || source != kind {
			t.Fatalf("got %q (%s), want %q (%s)", dir, source, want, kind)
		}
		env := strings.Join(environment(root, "python", cfg), "\n")
		if want != "" && !strings.Contains(env, "UNSLOTH_LLAMA_CPP_PATH="+want) {
			t.Fatal("child engine mismatch")
		}
	}
	check(Config{}, "", "")
	binary(shared)
	check(Config{}, shared, "shared")
	if !CanInstallLlama(root) {
		t.Fatal("shared engine must not block a private install")
	}
	binary(private)
	check(Config{}, private, "private")
	binary(selected)
	check(Config{LlamaDir: selected}, selected, "selected")
	if CanInstallLlama(root) {
		t.Fatal("existing installation would be replaced")
	}
	if err := InstallLlama(context.Background(), root, Config{Python: "unused"}, func(string) {}); err == nil || !strings.Contains(err.Error(), "已存在") {
		t.Fatal("must protect existing installation")
	}
}

func TestLlamaArchiveSafety(t *testing.T) {
	for _, tt := range []struct{ name, link string }{{"../outside", ""}, {"/absolute", ""}, {"lib", "../outside"}, {"lib", "/absolute"}, {"nested/../../outside", ""}} {
		dir := t.TempDir()
		p := filepath.Join(dir, "archive")
		f, e := os.Create(p)
		if e != nil {
			t.Fatal(e)
		}
		gz := gzip.NewWriter(f)
		tw := tar.NewWriter(gz)
		h := &tar.Header{Name: tt.name, Mode: 0700, Typeflag: tar.TypeReg}
		if tt.link != "" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = tt.link
		}
		if e = tw.WriteHeader(h); e != nil {
			t.Fatal(e)
		}
		tw.Close()
		gz.Close()
		f.Close()
		if e = extract(t.Context(), p, t.TempDir(), false); e == nil {
			t.Fatal("unsafe entry accepted", tt)
		}
	}
}
func TestLlamaUpgrade(t *testing.T) {
	path := os.Getenv("BQ_NATIVE_ARCHIVE")
	if path == "" {
		t.Skip("requires a local official release archive")
	}
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	mirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(b) }))
	defer mirror.Close()
	r := Release{Tag: "b12345", Asset: Asset{Name: "fixture.tar.gz", URL: mirror.URL, Size: int64(len(b)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(b))}}
	root := t.TempDir()
	old := filepath.Join(root, "llama.cpp")
	os.Mkdir(old, 0700)
	sentinel := filepath.Join(old, "keep")
	os.WriteFile(sentinel, []byte("old"), 0600)
	if e = Deploy(t.Context(), root, r, true, func(string) {}); e != nil {
		t.Fatal(e)
	}
	dir, src := LlamaDir(root, Config{})
	if src != "private" || dir == old {
		t.Fatal(dir, src)
	}
	r.Asset.Digest = "sha256:" + strings.Repeat("0", 64)
	if e = Deploy(t.Context(), root, r, true, func(string) {}); e == nil {
		t.Fatal("invalid digest accepted")
	}
	if current, _ := LlamaDir(root, Config{}); current != dir {
		t.Fatal("lost previous version")
	}
	if old, e := os.ReadFile(sentinel); e != nil || string(old) != "old" {
		t.Fatal("original modified")
	}
}
