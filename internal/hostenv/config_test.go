package hostenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateConfig(t *testing.T) {
	root := t.TempDir()
	cfg, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ShareHub = true
	if err = cfg.Save(root); err != nil {
		t.Fatal(err)
	}
	if actual, err := Load(root); err != nil || actual != cfg {
		t.Fatal(actual, err)
	}
	info, err := os.Stat(filepath.Join(root, "config.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("wrong config permissions")
	}
}
func TestRuntimeSelection(t *testing.T) {
	root := t.TempDir()
	cfg := Config{CacheDir: filepath.Join(root, "unmounted"), ShareHub: true}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("unused cache blocked shared cache: %v", err)
	}
	cfg.ShareHub = false
	if err := cfg.Validate(); err == nil {
		t.Fatal("active cache path must exist")
	}
	env := filepath.Join(root, "envs", "training-abc")
	private := venvPython(env)
	external := venvPython(root)
	for _, path := range []string{private, external} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("test"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BQTRAIN_PYTHON", external)
	active := filepath.Join(root, "envs", "active")
	if err := os.WriteFile(active, []byte("training-abc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if Interpreter(root, Config{}) != external || InstalledPython(root) != private || Interpreter(root, Config{Python: private}) != private {
		t.Fatal("interpreter priority mismatch")
	}
	if err := os.WriteFile(active, []byte("training-abc/../training-abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if InstalledPython(root) != "" {
		t.Fatal("accepted malformed active marker")
	}
}
