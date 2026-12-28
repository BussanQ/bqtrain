package engines

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEngineLifecycle(t *testing.T) {
	t.Setenv("BQTRAIN_VLLM_PYTHON", "")
	s := Store{Root: t.TempDir(), Platform: Platform{OS: "linux", Arch: "amd64", Device: "cuda"}}
	r := s.Platform.Release(VLLM)
	noop := func(string, int64, int64, string) {}
	fake := func(ctx context.Context, r Release, dir string, _ Progress) error {
		file := filepath.Join(dir, r.entry)
		if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			return e
		}
		return os.WriteFile(file, []byte("fixture"), 0700)
	}
	stage := func(ctx context.Context, v string, fn setup) error {
		base, e := s.read(VLLM)
		if e != nil {
			return e
		}
		r.Version = v
		return s.stage(ctx, r, base, noop, fn)
	}
	if e := stage(t.Context(), "A", fake); e != nil {
		t.Fatal(e)
	}
	a := s.Status(VLLM)
	if !a.Ready || a.Current.Version != "A" || a.Previous != nil {
		t.Fatal(a)
	}
	ctx, cancel := context.WithCancel(t.Context())
	if e := stage(ctx, "B", func(c context.Context, r Release, dir string, p Progress) error {
		cancel()
		return fake(c, r, dir, p)
	}); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if e := stage(t.Context(), "B", func(context.Context, Release, string, Progress) error { return errors.New("aborted") }); e == nil {
		t.Fatal("incomplete")
	}
	if x := s.Status(VLLM); x.Current.Dir != a.Current.Dir || !x.Ready || x.Previous != nil {
		t.Fatal(x)
	}
	if e := stage(t.Context(), "C", fake); e != nil {
		t.Fatal(e)
	}
	if e := s.Apply(t.Context(), VLLM, "rollback", noop); e != nil {
		t.Fatal(e)
	}
	v := s.Status(VLLM)
	if v.Current.Dir != a.Current.Dir || v.Previous.Version != "C" {
		t.Fatal(v)
	}
	active, e := s.Runtime(VLLM)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(active.Executable); e != nil {
		t.Fatal(e)
	}
	if s.Status(VLLM).Ready {
		t.Fatal("lost file not detected")
	}
	if e = stage(t.Context(), "D", fake); e != nil {
		t.Fatal(e)
	}
	if v = s.Status(VLLM); v.Current.Version != "D" || v.Previous.Version != "C" {
		t.Fatal(v)
	}
	if e = s.Apply(t.Context(), VLLM, "remove", noop); e != nil {
		t.Fatal(e)
	}
	if v = s.Status(VLLM); v.Ready || v.Current != nil || v.Previous != nil {
		t.Fatal(v)
	}
	files, _ := os.ReadDir(s.base(VLLM))
	if len(files) != 1 || files[0].Name() != "installed.json" {
		t.Fatal("stale package", files)
	}
	if e = os.WriteFile(filepath.Join(s.base(VLLM), "installed.json"), []byte(`{"current":{"dir":"../../","profile":"fixture","version":"a"}}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e = s.Apply(t.Context(), VLLM, "remove", noop); e == nil {
		t.Fatal("bad registry")
	}
}
func TestEngineProfiles(t *testing.T) {
	for _, tc := range []struct {
		os, device, id, tag string
		wsl                 bool
	}{
		{"linux", "cuda", VLLM, "vllm==0.35.0", false},
		{"windows", "cuda", SGLang, "sglang==1.0.0", true},
		{"linux", "rocm", VLLM, "vllm==0.34.0+rocm100", false},
		{"windows", "rocm", VLLM, "vllm==0.30.0+rocm723", true},
		{"windows", "cuda", ExLlama, "[cu13]", false},
	} {
		r := Platform{OS: tc.os, Arch: "amd64", Device: tc.device}.Release(tc.id)
		args, _, e := corePackages(r, "model path")
		if r.WSL != tc.wsl || e != nil || r.Reason != "" || !strings.Contains(strings.Join(args, " "), tc.tag) {
			t.Fatal(tc, r, args, e)
		}
	}
	for _, p := range []string{"~/model", "//shared/network", "C:/../w", "D:/data:ads"} {
		if _, e := WSLPath(p); e == nil {
			t.Fatal(p)
		}
	}
	if p, e := WSLPath(`D:\文件夹\my model`); e != nil || p != "/mnt/d/文件夹/my model" {
		t.Fatal(p, e)
	}
}
func TestStrataLifecycle(t *testing.T) {
	if os.Getenv("BQTRAIN_STRATA_TEST") != "1" || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("opt in to downloading the published Strata control CLI")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("TMPDIR", root)
	s := Store{Root: root, Platform: Host("mlx")}
	for _, a := range []string{"install", "repair", "rollback", "remove"} {
		if e := s.Apply(t.Context(), Strata, a, func(p string, n, m int64, line string) {
			if p == "verify" {
				t.Log(line)
			}
		}); e != nil {
			t.Fatal(a, e)
		}
		v := s.Status(Strata)
		if v.Ready != (a != "remove") {
			t.Fatal(v)
		}
	}
}
