package engines

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnginePublishedArchives(t *testing.T) {
	dir := os.Getenv("BQTRAIN_ENGINE_FIXTURES")
	if dir == "" {
		t.Skip("set BQTRAIN_ENGINE_FIXTURES to test original release archives")
	}
	for _, p := range []Platform{{OS: "darwin", Arch: "arm64", Device: "mlx"}, {OS: "windows", Arch: "amd64", Device: "cuda"}, {OS: "linux", Arch: "amd64", Device: "cuda"}} {
		for _, id := range IDs() {
			spec := p.Release(id)
			a := spec.pkg
			if spec.Reason != "" || a.url == "" {
				continue
			}
			t.Run(p.OS+"/"+id, func(t *testing.T) {
				name := filepath.Base(a.url)
				if id == ExLlama {
					name = "tabby.tar.gz"
				}
				f, e := os.Open(filepath.Join(dir, name))
				if e != nil {
					t.Fatal(e)
				}
				defer f.Close()
				h := sha256.New()
				n, e := io.Copy(h, f)
				if n != a.size || e != nil || fmt.Sprintf("%x", h.Sum(nil)) != a.digest {
					t.Fatal("bad release", name, n, e)
				}
				root := t.TempDir()
				if e = a.extract(t.Context(), root, f, n); e != nil {
					t.Fatal(e)
				}
				filename := spec.entry
				if spec.script != "" {
					if _, e = os.Stat(filepath.Join(root, spec.script)); e != nil {
						t.Fatal(e)
					}
				}
				if id == ExLlama {
					filename = "pyproject.toml"
				}
				s, e := os.Stat(filepath.Join(root, filename))
				if e != nil || !s.Mode().IsRegular() {
					t.Fatal(filename, e)
				}
				if p.OS != "windows" && id != ExLlama && s.Mode()&0111 == 0 {
					t.Error("missing executable", filename)
				}
			})
		}
	}
}
func TestEngineArchiveConfined(t *testing.T) {
	for _, tc := range []struct{ name, link string }{{"../escape", ""}, {"safe", "../outside"}, {"safe", "/etc"}, {"C:/f", ""}, {"\\\\network", ""}, {"alias", "dir/../../f"}} {
		out := t.TempDir()
		f, e := os.CreateTemp(t.TempDir(), "tar")
		if e != nil {
			t.Fatal(e)
		}
		defer f.Close()
		gzipper := gzip.NewWriter(f)
		w := tar.NewWriter(gzipper)
		h := &tar.Header{Name: tc.name, Mode: 0600, Typeflag: tar.TypeReg}
		if tc.link != "" {
			h.Typeflag = tar.TypeSymlink
			h.Linkname = tc.link
		}
		if e = w.WriteHeader(h); e != nil {
			t.Fatal(e)
		}
		w.Close()
		gzipper.Close()
		if e = (archive{}).extract(t.Context(), out, f, 1); e == nil {
			t.Fatal("unsafe entry", tc)
		}
	}
	for _, id := range IDs() {
		r := Platform{OS: "linux", Arch: "amd64", Device: "cuda"}.Release(id)
		if !Server(id) || r.pkg.url != "" && (!strings.HasPrefix(r.pkg.url, "https://") || len(r.pkg.digest) != 64) {
			t.Fatal(id)
		}
	}
}

func TestMediaEngineArchives(t *testing.T) {
	dir := os.Getenv("BQTRAIN_ENGINE_FIXTURES")
	if dir == "" {
		t.Skip("use locally cached public packages")
	}
	for _, item := range []Platform{{OS: "darwin", Arch: "arm64"}, {OS: "darwin", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "linux", Arch: "amd64", Device: "cpu"}, {OS: "linux", Arch: "amd64", Device: "cuda"}, {OS: "windows", Arch: "amd64", Device: "cpu"}, {OS: "windows", Arch: "amd64", Device: "cuda"}} {
		r := item.Release(Audio)
		t.Run(r.Profile, func(t *testing.T) {
			if !Managed(r.ID) || Server(r.ID) || r.Reason != "" {
				t.Fatal(r)
			}
			f, e := os.Open(filepath.Join(dir, filepath.Base(r.pkg.url)))
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			h := sha256.New()
			n, e := io.Copy(h, f)
			if e != nil || n != r.pkg.size || fmt.Sprintf("%x", h.Sum(nil)) != r.pkg.digest {
				t.Fatal(e, n)
			}
			folder := t.TempDir()
			if e = r.pkg.extract(t.Context(), folder, f, n); e != nil {
				t.Fatal(e)
			}
			if st, e := os.Stat(filepath.Join(folder, r.entry)); e != nil || !st.Mode().IsRegular() {
				t.Fatal(r.entry, e)
			}
			lib, e := os.Open(filepath.Join(dir, filepath.Base(r.phonemes.url)))
			if e != nil {
				t.Fatal(e)
			}
			defer lib.Close()
			h.Reset()
			m, e := io.Copy(h, lib)
			if e != nil || m+n != r.Size || fmt.Sprintf("%x", h.Sum(nil)) != r.phonemes.digest {
				t.Fatal(e, m)
			}
			if e = r.phonemes.extract(t.Context(), folder, lib, m); e != nil || speechLibraryDir(folder, r.System) == "" {
				t.Fatal("speech runtime", e)
			}
			if _, e = os.Stat(filepath.Join(folder, "tools")); !os.IsNotExist(e) {
				t.Fatal("unnecessary tools extracted")
			}
		})
	}
}
func TestMediaEngineInstall(t *testing.T) {
	if os.Getenv("BQTRAIN_ENGINE_AUDIO_TEST") != "1" {
		t.Skip("isolated install and binary checks")
	}
	store := Store{Root: t.TempDir(), Platform: Host("cpu")}
	t.Setenv("HOME", t.TempDir())
	for _, id := range []string{Audio, Whisper} {
		t.Run(id, func(t *testing.T) {
			messages := []string{}
			log := func(phase string, a, b int64, msg string) { messages = append(messages, msg) }
			if e := store.Apply(t.Context(), id, "install", log); e != nil {
				t.Fatal(e, messages[max(0, len(messages)-9):])
			}
			r, e := store.Runtime(id)
			if e != nil || !executable(r.Executable) {
				t.Fatal(r, e)
			}
			if id == Audio && speechLibraryDir(filepath.Dir(r.Executable), store.Platform.OS) == "" {
				t.Fatal("missing eSpeak NG")
			}
			if e = store.Apply(t.Context(), id, "remove", log); e != nil || store.Status(id).Ready {
				t.Fatal(e)
			}
		})
	}
}
