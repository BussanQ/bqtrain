//go:build !windows

package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Deliberately opt in: this launches the installed Studio in a new workspace.
func TestManagedStudioLifecycle(t *testing.T) {
	if os.Getenv("BQTRAIN_ENGINE_TEST") != "1" {
		t.Skip("needs a Studio Python installation")
	}
	// Studio deliberately refuses system temporary folders as RAG sources.
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(cwd, "bq-session-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	cfg := Config{Tools: false}
	pass := ""
	for i := 0; i < 2; i++ {
		proc, pwd, err := Launch(root, cfg, func(line string) {
			if t.Failed() {
				t.Log(line)
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		defer proc.Stop()
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		origin, err := proc.WaitReady(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if pwd == "" || i > 0 && pwd != pass {
			t.Fatal("local password changed across restart")
		}
		pass = pwd
		client, err := NewClient(origin)
		if err != nil {
			t.Fatal(err)
		}
		if err = client.Login(ctx, "unsloth", pwd); err != nil {
			t.Fatal(err)
		}
		var state struct {
			Supported bool `json:"native_path_leases_supported"`
		}
		if err = client.Get(ctx, "/api/health", &state); err != nil || !state.Supported {
			t.Fatalf("unexpected health status %+v: %v", state, err)
		}
		if i == 0 {
			post := func(method, path string, v any) map[string]any {
				data, _ := json.Marshal(v)
				r, err := http.NewRequestWithContext(ctx, method, path, bytes.NewReader(data))
				if err != nil {
					t.Fatal(err)
				}
				r.Header.Set("Content-Type", "application/json")
				res, err := client.Do(r)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				if res.StatusCode/100 != 2 {
					b, _ := io.ReadAll(res.Body)
					t.Fatalf("%s: %d %.500s", path, res.StatusCode, b)
				}
				var result map[string]any
				if err = json.NewDecoder(res.Body).Decode(&result); err != nil {
					t.Fatal(err)
				}
				return result
			}
			path := filepath.Join(root, "sample-documents")
			if err = os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			kb := post("POST", "/api/rag/knowledge-bases", map[string]any{"name": "temporary"})
			grant, err := proc.FolderGrant(path)
			if err != nil {
				t.Fatal(err)
			}
			linked := post("POST", "/api/rag/knowledge-bases/"+kb["id"].(string)+"/linked-folders", map[string]any{"nativePathLease": grant, "autoSync": false})
			if linked["linkedFolder"] == nil {
				t.Fatal("folder not linked")
			}
			now := time.Now().UnixMilli()
			p := post("POST", "/api/chat/projects", map[string]any{"id": "test-session", "name": "Fixture", "createdAt": now, "updatedAt": now})
			resolved, _ := filepath.EvalSymlinks(root)
			if ok, e := filepath.Rel(resolved, p["rootPath"].(string)); e != nil || !filepath.IsLocal(ok) {
				t.Fatalf("project outside app root: %v", p["rootPath"])
			}
			// Verify that the editable skills root is private to this installation.
			skillName := "fixture-" + filepath.Base(root)[len("bq-session-"):]
			post("POST", "/api/skills", map[string]any{"name": skillName, "description": "For this test only", "instructions": "Reply with the word fixture."})
			if _, err = os.Stat(filepath.Join(root, "skills", skillName, "SKILL.md")); err != nil {
				t.Fatal("missing skill in temporary workspace", err)
			}
			post("PUT", "/api/skills/"+skillName+"/enabled", map[string]bool{"enabled": false})
			var manifest struct {
				Enabled      bool
				Instructions string
			}
			if err = client.Get(ctx, "/api/skills/"+skillName, &manifest); err != nil || manifest.Enabled || manifest.Instructions == "" {
				t.Fatal("unexpected skill state", err)
			}
			// Exercise the documented provider envelope without saving secrets.
			encrypted, err := client.EncryptCredential(ctx, "fixture-key")
			if err != nil || len(encrypted) < 20 {
				t.Fatal(err)
			}
			account := post("POST", "/api/accounts", map[string]string{"username": "bq-test-member"})
			member, err := NewClient(origin)
			if err != nil {
				t.Fatal(err)
			}
			defer member.Close()
			code := account["setup_code"].(string)
			if err = member.Login(ctx, "bq-test-member", code); !errors.Is(err, ErrChangeRequired) {
				t.Fatalf("unexpected setup state: %v", err)
			}
			newPass := rand.Text()
			if err = member.ChangePassword(ctx, code, newPass, ""); err != nil {
				t.Fatal(err)
			}
			if err = member.Get(ctx, "/api/auth/account", &state); err != nil {
				t.Fatal(err)
			}
			pass = rand.Text()
			if err = client.ChangePassword(ctx, "", pass, root); err != nil {
				t.Fatal(err)
			}
			if err = client.Get(ctx, "/api/auth/account", &state); err != nil {
				t.Fatal(err)
			}
		}
		client.Close()
		proc.Stop()
		select {
		case <-proc.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("process not reaped")
		}
	}
}
