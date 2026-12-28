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
	if Interpreter(root, Config{}) != external || InstalledPython(root) != private ||
		Interpreter(root, Config{Python: private}) != private {
		t.Fatal("interpreter priority mismatch")
	}
	if err := os.WriteFile(active, []byte("training-abc/../training-abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if InstalledPython(root) != "" {
		t.Fatal("accepted malformed active marker")
	}
}

func TestDedicatedWorkspacePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	old := filepath.Join(home, ".unsloth", "studio")
	if e := os.MkdirAll(old, 0700); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"relative", home, filepath.Dir(home), old, filepath.Join(old, "nested", "new"), filepath.Join(home, "new\ninvalid")} {
		t.Setenv("BQTRAIN_HOME", p)
		if dir, err := Root(); err == nil {
			t.Errorf("accepted %q as %q", p, dir)
		}
	}
	valid := filepath.Join(home, "training", "new")
	t.Setenv("BQTRAIN_HOME", valid)
	if dir, err := Root(); err != nil || dir != valid {
		t.Fatal(dir, err)
	}
	if _, err := os.Stat(valid); !os.IsNotExist(err) {
		t.Fatal("path validation created a directory")
	}
	alias := filepath.Join(home, "alias")
	if err := os.Symlink(old, alias); err != nil {
		t.Skip("cannot create test symlinks")
	}
	t.Setenv("BQTRAIN_HOME", filepath.Join(alias, "future", "workspace"))
	if _, err := Root(); err == nil {
		t.Fatal("followed a parent symlink into a different app")
	}
	t.Setenv("BQTRAIN_HOME", "")
	if err := os.Symlink(old, filepath.Join(home, ".bqtrain")); err != nil {
		t.Fatal(err)
	}
	if _, err := Root(); err == nil {
		t.Fatal("default workspace must not point to another app")
	}
}
