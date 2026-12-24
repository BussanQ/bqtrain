package studio

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLlamaSelection(t *testing.T) {
	root, home, selected := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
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
