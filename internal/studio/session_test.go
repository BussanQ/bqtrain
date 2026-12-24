package studio

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestStudioPaths(t *testing.T) {
	for _, p := range []string{"/api/inference/chat/completions", "/api/chat/threads/1?archived=1", "/v1/models", "/api/library/items/download?id=path%2Fitem", "/api/models/config/%2FUsers%2Ftest%2Fmodel", "/api/models/loras/%2Ftmp%2Fsample/base-model"} {
		if !ValidPath(p) {
			t.Errorf("should be accepted: %s", p)
		}
	}
	for _, p := range []string{"https://invalid.test/api/abc", "//invalid.test/api/models", "/api/%2E%2e/test", "/api/..%2ftest", "/api/./test", "/api/a\\b", "/api/%00", "/other", "/api/models/config/%2F..%2Ftest", "/api/models/config/https:%2F%2Fexample.org", "/api/models/config/%2F%2Fbad", "/api/chat//bad"} {
		if ValidPath(p) {
			t.Errorf("should be rejected: %s", p)
		}
	}
	for _, p := range []string{"http://host.invalid", "http://user:pass@localhost/", "https://studio.test/api", "https://example.test?a=1"} {
		if _, err := NewClient(p); err == nil {
			t.Errorf("not a Studio origin: %s", p)
		}
	}
}
func TestSessionRotation(t *testing.T) {
	var refresh atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			json.NewEncoder(w).Encode(tokens{Access: "old", Refresh: "r"})
		case "/api/auth/refresh":
			refresh.Add(1)
			json.NewEncoder(w).Encode(tokens{Access: "new", Refresh: "r2"})
		case "/api/health":
			if r.Header.Get("Authorization") != "Bearer new" {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte("{}"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer s.Close()
	c, err := NewClient(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err = c.Login(context.Background(), "u", "p"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var resp any
			if err := c.Get(context.Background(), "/api/health", &resp); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := refresh.Load(); n != 1 {
		t.Errorf("expected one refresh, got %d", n)
	}
}
func TestPrivateConfig(t *testing.T) {
	root := t.TempDir()
	cfg, err := Load(root)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Port = 8751
	if err = cfg.Save(root); err != nil {
		t.Fatal(err)
	}
	if actual, err := Load(root); err != nil || actual != cfg {
		t.Fatal(actual, err)
	}
	pass, first, err := credential(root)
	if err != nil || !first || len(pass) < 32 {
		t.Fatal("missing fresh local account")
	}
	p, err := os.Stat(filepath.Join(root, "local.key"))
	if err != nil || p.Mode().Perm() != 0600 {
		t.Fatal("wrong key permissions")
	}
	t.Setenv("UNSLOTH_STUDIO_PASSWORD", "no-inherit")
	t.Setenv("HF_TOKEN", "no-inherit")
	env := strings.Join(environment(root, "python", cfg), "\n")
	if strings.Contains(env, "no-inherit") {
		t.Error("ambient credentials leaked")
	}
	if !strings.Contains(env, "UNSLOTH_STUDIO_HOME="+filepath.Join(root, "studio")) {
		t.Error("workspace not isolated")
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
	env := filepath.Join(root, "envs", "studio-abc")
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
	if err := os.WriteFile(active, []byte("studio-abc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if Interpreter(root, Config{}) != external || InstalledPython(root) != private || Interpreter(root, Config{Python: private}) != private {
		t.Fatal("interpreter priority mismatch")
	}
	if err := os.WriteFile(active, []byte("studio-abc/../studio-abc"), 0600); err != nil {
		t.Fatal(err)
	}
	if InstalledPython(root) != "" {
		t.Fatal("accepted malformed active marker")
	}
}
