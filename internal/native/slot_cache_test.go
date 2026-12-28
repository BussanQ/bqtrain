package native

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const slotEndpoint = "settings/client-access"

func TestSlotCacheLifecycle(t *testing.T) {
	s := testService(t)
	bin := join(s.root, "fixture-engine")
	model := join(s.root, "m.gguf")
	for _, p := range []string{bin, model} {
		if e := os.WriteFile(p, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	candidate := &server{engine: "llama.cpp", file: model}
	if len(s.slotArgs(candidate, bin, nil)) > 0 || candidate.slots != nil {
		t.Fatal("unexpected opt in")
	}
	body := M{"origins": []string{}, "keep_kv": true}
	agentAPI(t, s, "PUT", slotEndpoint, body, 400)
	body["confirm_kv"] = true
	agentAPI(t, s, "PUT", slotEndpoint, body, 200)

	var saved, restored atomic.Int32
	const data = "fixture snapshot"
	var wd string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing authentication")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/chat/completions" {
			fmt.Fprint(w, "{}")
			return
		}
		var m M
		if json.NewDecoder(r.Body).Decode(&m) != nil || !filepath.IsLocal(str(m, "filename")) ||
			r.URL.Path != "/slots/0" {
			t.Error("invalid slot request")
			w.WriteHeader(400)
			return
		}
		name := str(m, "filename")
		if r.URL.Query().Get("action") == "save" {
			if !slotStaging.MatchString(name) {
				t.Error(name)
			}
			if e := os.WriteFile(join(wd, name), []byte(data), 0644); e != nil {
				t.Error(e)
			}
			saved.Add(1)
			fmt.Fprint(w, `{"id_slot":0,"n_saved":3}`)
			return
		}
		if b, e := os.ReadFile(join(wd, name)); e != nil || string(b) != data || !slotFile.MatchString(name) {
			t.Error("invalid handoff", e)
		}
		restored.Add(1)
		fmt.Fprint(w, `{"id_slot":0,"n_restored":3}`)
	}))
	defer fake.Close()
	fresh := func(ctx string) *server {
		srv := &server{engine: "llama.cpp", file: model, base: fake.URL, key: "test-key", alias: randomID()}
		args := s.slotArgs(
			srv,
			bin,
			[]string{"--model", model, "--alias", srv.alias, "--parallel", "1", "--ctx-size", ctx},
		)
		where := slices.Index(args, "--slot-save-path")
		if where < 0 || srv.slots == nil {
			t.Fatal("slot save path missing")
		}
		if wd == "" {
			wd = args[where+1]
		} else if wd != args[where+1] {
			t.Fatal("unexpected cache directory")
		}
		return srv
	}
	authorized := context.WithValue(t.Context(), savedConversation{}, true)
	send := func(ctx context.Context, srv *server) {
		res, e := srv.do(ctx, "/v1/chat/completions", M{})
		if e != nil {
			t.Fatal(e)
		}
		res.Body.Close()
	}
	srv := fresh("256")
	send(authorized, srv)
	stopped, cancel := context.WithCancel(t.Context())
	defer cancel()
	srv.cancel = cancel
	s.mu.Lock()
	s.idle = time.Minute
	s.models = []*server{srv}
	s.mu.Unlock()
	s.expireIdle(time.Now())
	select {
	case <-stopped.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("retirement blocked")
	}
	s.mu.Lock()
	s.models = nil
	s.mu.Unlock()
	if saved.Load() != 1 || num(agentAPI(t, s, "GET", slotEndpoint, nil, 200), "kv_bytes") != len(data) {
		t.Fatal("save failed")
	}
	s.transferSlots(t.Context(), fresh("512"), false)
	if restored.Load() != 0 {
		t.Fatal("restored incompatible context")
	}
	next := fresh("256")
	s.transferSlots(t.Context(), next, false)
	if restored.Load() != 1 || !next.slots.used.Load() {
		t.Fatal("restore failed")
	}
	// A borrowed descriptor or temporary request must disqualify the host.
	guest := *next
	send(t.Context(), &guest)
	send(authorized, next)
	s.transferSlots(t.Context(), next, true)
	if saved.Load() != 1 {
		t.Fatal("guest slot persisted")
	}
	last := fresh("256")
	send(authorized, last)
	s.transferSlots(t.Context(), last, true)
	contents, e := os.ReadDir(wd)
	if e != nil || len(contents) != 1 {
		t.Fatal(e, len(contents))
	}
	if e = os.WriteFile(join(wd, contents[0].Name()), []byte("tampered"), 0600); e != nil {
		t.Fatal(e)
	}
	s.transferSlots(t.Context(), fresh("256"), false)
	if restored.Load() != 1 {
		t.Fatal("restored modified file")
	}
	s.transferSlots(t.Context(), last, true)
	agentAPI(t, s, "POST", slotEndpoint, M{"action": "clear_slots", "confirmed": true}, 200)
	s.transferSlots(t.Context(), last, true)
	if contents, e = os.ReadDir(wd); e != nil || len(contents) != 0 {
		t.Fatal("stale session resaved")
	}
	next = fresh("256")
	send(authorized, next)
	s.transferSlots(t.Context(), next, true)
	agentAPI(t, s, "PUT", slotEndpoint, M{"origins": []string{}}, 200)
	if contents, e = os.ReadDir(wd); e != nil || len(contents) != 0 {
		t.Fatal("cache survived opt out")
	}
}
func TestSlotCacheBudget(t *testing.T) {
	dir, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer dir.Close()
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("%064x-0-%s.kv", i, strings.Repeat("a", 64))
		if e = dir.WriteFile(name, []byte("data"), 0600); e != nil {
			t.Fatal(e)
		}
		when := time.Unix(123+int64(i), 0)
		if e = dir.Chtimes(name, when, when); e != nil {
			t.Fatal(e)
		}
	}
	if e = dir.WriteFile("unrelated", []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = dir.WriteFile("stage-"+randomID()+".part", []byte("partial"), 0600); e != nil {
		t.Fatal(e)
	}
	size, e := pruneSlotFiles(dir, 9)
	if e != nil || size != 8 {
		t.Fatal(size, e)
	}
	files, e := listSlotFiles(dir)
	if e != nil || len(files) != 2 || !strings.HasPrefix(files[0].name, fmt.Sprintf("%064x-", 3)) {
		t.Fatal(files, e)
	}
	if _, e = dir.Stat("unrelated"); e != nil {
		t.Fatal("unrelated file changed")
	}
}
