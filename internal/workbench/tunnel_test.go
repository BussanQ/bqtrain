//go:build !windows

package workbench

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTemporaryLink(t *testing.T) {
	root := t.TempDir()
	// Only simulate the address announcement. No external tunnel or remote listener.
	fake := filepath.Join(root, "cloudflared")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf 'https://web-test.trycloudflare.com |\\n' >&2\nexec /bin/sleep 10\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root)
	b := testApp(t, t.TempDir())
	if e := b.openTunnel(tunnelConfig{}); e == nil {
		t.Fatal("tunnel without owner password")
	}
	invite, e := b.Owner.IssueSetup("owner", "owner")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.Owner.SignIn("owner", "temporary-password", field(invite, "code")); e != nil {
		t.Fatal(e)
	}
	if e = b.openTunnel(tunnelConfig{}); e != nil {
		t.Fatal(e)
	}
	var handler http.Handler
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		b.mu.Lock()
		if b.tunnel.state == "running" {
			handler = b.tunnel.srv.Handler
		}
		b.mu.Unlock()
		if handler != nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if handler == nil {
		t.Fatal("missing handler")
	}
	check := func(host string, want int) {
		t.Helper()
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = host
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatal(w.Code)
		}
	}
	check("web-test.trycloudflare.com", 200)
	check("other.trycloudflare.com", 403)
	b.stopTunnel()
	check("web-test.trycloudflare.com", 403)
}
