package native

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type fixtureDesktopClient struct {
	dir           string
	running, fail atomic.Bool
	quits         atomic.Int32
}

func (f *fixtureDesktopClient) Directory() string                     { return f.dir }
func (f *fixtureDesktopClient) Installed() bool                       { return true }
func (f *fixtureDesktopClient) Running(context.Context) (bool, error) { return f.running.Load(), nil }
func (f *fixtureDesktopClient) Open(context.Context) error {
	if f.fail.Load() {
		return errors.New("mock open failed")
	}
	f.running.Store(true)
	return nil
}
func (f *fixtureDesktopClient) Quit(context.Context) error {
	f.quits.Add(1)
	f.running.Store(false)
	return nil
}

func TestClientDesktopGateway(t *testing.T) {
	s, api := protocolFixture(t)
	f := &fixtureDesktopClient{dir: t.TempDir()}
	s.desktopClient.app = f
	const path = "settings/claude-desktop"
	inspect := func() M { return agentAPI(t, s, "GET", path, nil, 200) }
	post := func(cfg M, status int) M { return agentAPI(t, s, "POST", path, cfg, status) }
	state := inspect()
	change := M{
		"action":    "connect",
		"revision":  state["revision"],
		"model_id":  api["model"],
		"running":   false,
		"pid":       0,
		"confirmed": true,
	}
	f.running.Store(true)
	post(change, 400)
	change["running"] = true
	post(change, 400)
	if f.quits.Load() != 0 {
		t.Fatal("quit without confirmation")
	}
	change["confirm_quit"] = true
	f.fail.Store(true)
	post(change, 400)
	if inspect()["pending"] == true {
		t.Fatal("failed launch left a profile")
	}
	f.fail.Store(false)
	change["running"] = false
	post(change, 200)
	info := inspect()
	if info["active"] != true || info["running"] != true || strings.Contains(encode(info), "bqd-") {
		t.Fatal(info)
	}
	read := func(name string) M {
		b, e := os.ReadFile(filepath.Join(f.dir, name))
		var out M
		if e != nil || json.Unmarshal(b, &out) != nil {
			t.Fatal(e)
		}
		return out
	}
	index := read("_meta.json")
	entry := read(str(index, "appliedId") + ".json")
	endpoint, key := str(entry, "inferenceGatewayBaseUrl"), str(entry, "inferenceGatewayApiKey")
	if key == "" || key == api["key"] || endpoint == api["base"] {
		t.Fatal("reused credentials")
	}
	send := func(route, key, model string, status int) {
		t.Helper()
		req, _ := http.NewRequestWithContext(
			t.Context(),
			"POST",
			endpoint+route,
			strings.NewReader(encode(M{"model": model, "messages": []M{{"role": "user", "content": "test"}}})),
		)
		req.Header.Set("Authorization", "Bearer "+key)
		result, e := loopback.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		result.Body.Close()
		if result.StatusCode != status {
			t.Fatal(route, result.StatusCode)
		}
	}
	send("/mcp", key, "", 404)
	send(messagePath, key, "unknown", 404)
	send(messagePath, "bad-token", str(api, "model"), 401)
	send(messagePath, key, str(api, "model"), 200)
	stop := M{"action": "disconnect", "confirmed": true, "revision": info["revision"], "running": true}
	post(stop, 400)
	stop["confirm_quit"] = true
	post(stop, 200)
	if info = inspect(); info["pending"] == true || info["active"] == true {
		t.Fatal(info)
	}
	if res, e := loopback.Get(endpoint + "/v1/models"); e == nil {
		res.Body.Close()
		t.Fatal("listener leak")
	}
	change["revision"] = info["revision"]
	post(change, 200)
	// Observe the running client on at least one check before simulating exit.
	time.Sleep(1200 * time.Millisecond)
	f.running.Store(false)
	for range 40 {
		if inspect()["pending"] == false {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("profile remained active after application exit")
}
