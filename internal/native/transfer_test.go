package native

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sampleFile(name, data string) file {
	f := file{Name: name, Size: int64(len(data))}
	f.LFS.SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(data)))
	return f
}

func TestTransferRetryMirror(t *testing.T) {
	s := testService(t)
	const rev = "1234567890abcdef"
	const repo = "example/repo"
	const folder = "models--example--repo"
	const body = "original"
	var mirrorHits, primaryHits atomic.Int32
	alternate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mirrorHits.Add(1)
		if r.Header.Get("Authorization") != "" || r.Header.Get("Range") != "" || !strings.HasPrefix(r.URL.Path, "/"+repo+"/resolve/"+rev+"/") {
			t.Error("unbound alternate request")
		}
		if strings.HasSuffix(r.URL.Path, "bad.json") {
			fmt.Fprint(w, "mismatch")
			return
		}
		fmt.Fprint(w, body)
	}))
	defer alternate.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		primaryHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing credential")
		}
		if strings.HasSuffix(r.URL.Path, "denied.json") {
			w.WriteHeader(403)
			return
		}
		if r.Header.Get("Range") == "" {
			w.Header().Set("Content-Length", "8")
			fmt.Fprint(w, "ori")
			return
		}
		if r.Header.Get("Range") != "bytes=3-" {
			t.Error("wrong resume range")
		}
		if strings.HasSuffix(r.URL.Path, "resume.json") {
			http.ServeContent(w, r, "file", time.Time{}, strings.NewReader(body))
			return
		}
		w.WriteHeader(503)
	}))
	defer origin.Close()
	if e := s.set("hub_hf_endpoint", origin.URL); e != nil {
		t.Fatal(e)
	}
	if _, e := s.token("fixture"); e != nil {
		t.Fatal(e)
	}
	if e := s.set("bq_fallback_endpoint", alternate.URL); e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("GET", "/", nil)
	o, e := s.modelOrigin(req, repo, "huggingface")
	if e != nil {
		t.Fatal(e)
	}
	if e = s.set("hub_hf_endpoint", alternate.URL); e != nil {
		t.Fatal(e)
	}
	changed, e := s.modelOrigin(req, repo, "huggingface")
	if e != nil || changed.token != "" {
		t.Fatal("credential crossed primary endpoint")
	}
	for _, name := range []string{"resume.json", "mirror.json", "bad.json", "denied.json"} {
		t.Run(name, func(t *testing.T) {
			root, e := os.OpenRoot(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			defer root.Close()
			if e = cacheDir(root, join(folder, ".bq-part")); e != nil {
				t.Fatal(e)
			}
			d := &download{repo: repo, source: o.source, staged: map[string]string{}}
			start := time.Now()
			err := s.transferMember(t.Context(), d, root, o, rev, folder, sampleFile(name, body))
			if name == "denied.json" {
				if err == nil || d.retries != 0 {
					t.Fatal("retried permanent failure")
				}
				return
			}
			if time.Since(start) < 240*time.Millisecond || d.bytes != int64(len(body)) {
				t.Fatal(d.status())
			}
			if name == "resume.json" {
				if d.retries != 1 || d.switched || err != nil {
					t.Fatal(d.status(), err)
				}
				return
			}
			if !d.switched || d.retries != 2 || (err != nil) != (name == "bad.json") || (len(d.staged) == 0) != (err != nil) {
				t.Fatal(d.status(), err)
			}
		})
	}
	if primaryHits.Load() != 7 || mirrorHits.Load() != 2 {
		t.Fatal(primaryHits.Load(), mirrorHits.Load())
	}
}

func TestTransferPool(t *testing.T) {
	s := testService(t)
	var active, peak atomic.Int32
	data := strings.Repeat("a", 8192)
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		time.Sleep(15 * time.Millisecond)
		fmt.Fprint(w, data)
	}))
	defer h.Close()
	if e := s.set("download_speed_limit_mbps", 2); e != nil {
		t.Fatal(e)
	}
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	const folder = "models--example--repo"
	if e := cacheDir(root, join(folder, ".bq-part")); e != nil {
		t.Fatal(e)
	}
	d := &download{repo: "example/repo", source: "huggingface", staged: map[string]string{}}
	files := []file{}
	for i := range 12 {
		files = append(files, sampleFile(fmt.Sprintf("dir/%d.json", i), data))
	}
	start := time.Now()
	if e = s.fetchMembers(t.Context(), d, root, modelOrigin{repo: d.repo, endpoint: h.URL}, "12345678", folder, files, false); e != nil {
		t.Fatal(e)
	}
	if n := peak.Load(); n <= 1 || n > transferWorkers || time.Since(start) < 375*time.Millisecond || len(d.staged) != len(files) || d.bytes != planSize(files) {
		t.Fatal(n, time.Since(start), d.bytes)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if waitRetry(ctx, 2) != context.Canceled || s.bandwidth.wait(ctx, 100000, 1) != context.Canceled {
		t.Fatal("ignored cancellation")
	}
}
