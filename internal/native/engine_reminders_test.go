package native

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"bqtrain/internal/engines"
	"bqtrain/internal/hostenv"
)

func TestEngineReminderInterval(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for name, days := range map[string]int{"daily": 1, "weekly": 7, "biweekly": 14, "monthly": 30} {
		at := now.Add(-time.Duration(days) * 24 * time.Hour)
		if !reminderDue(name, int(at.UnixMilli()), at, now) || reminderDue(name, int(at.UnixMilli()+1), at, now) {
			t.Fatal(name)
		}
	}
	if reminderDue("off", 0, time.Time{}, now) || reminderDue("always", 0, now, now) ||
		!reminderDue("always", 0, time.Time{}, now) {
		t.Fatal("unexpected startup frequency")
	}
	st := engines.Status{Release: engines.Release{Version: "2"}, Current: &engines.Generation{Version: "1"}, Ready: true}
	if engineNotice(st)["update_available"] != true {
		t.Fatal("missing managed release")
	}
	st.Custom = true
	if engineNotice(st)["update_available"] == true {
		t.Fatal("managing custom binary")
	}
}
func TestEngineReminderCheck(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	s := testService(t)
	dir := filepath.Join(s.root, "llama.cpp")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	bin := "llama-server"
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	for name, body := range map[string]string{bin: "test only", ".bq-version": "b4999"} {
		if e := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); e != nil {
			t.Fatal(e)
		}
	}
	var calls atomic.Int32
	s.fetchLatest = func(context.Context) (hostenv.Release, error) {
		calls.Add(1)
		return hostenv.Release{Tag: "b5000"}, nil
	}
	const base = "settings/engine-reminders"
	check := func(action string) M { return agentAPI(t, s, "POST", base, M{"action": action}, 200) }
	if v := check("due"); calls.Load() != 0 || len(obj(v["pending"])) != 0 {
		t.Fatal("network before opt-in")
	}
	agentAPI(t, s, "PUT", base, M{"llama": "always", "audio": "never"}, 400)
	agentAPI(t, s, "PUT", base, M{"llama": "weekly", "audio": "off"}, 200)
	if v := check("due"); calls.Load() != 1 || obj(v["pending"])["llama.cpp"] != "b5000" {
		t.Fatal(v)
	}
	if v := check("due"); calls.Load() != 1 || len(obj(v["pending"])) != 0 {
		t.Fatal("repeated alert")
	}
	check("check")
	if calls.Load() != 2 {
		t.Fatal("manual refresh not requested")
	}
	version := M{"llama.cpp": "b5000"}
	update := func(action string) M {
		return agentAPI(t, s, "POST", base, M{"action": action, "versions": version}, 200)
	}
	for _, a := range []string{"skip", "hide"} {
		update(a)
		if v := check("check"); len(obj(v["pending"])) != 0 {
			t.Fatal("not silenced", a, v)
		}
		update("undo")
		if v := check("check"); obj(v["pending"])["llama.cpp"] != "b5000" {
			t.Fatal("undo skipped release", v)
		}
	}
	agentAPI(t, s, "POST", base, M{"action": "apply", "versions": version}, 400)
	agentAPI(t, s, "POST", base, M{"action": "apply", "versions": M{"llama.cpp": "b6000"}, "confirmed": true}, 400)
	update("skip")
	s.fetchLatest = func(context.Context) (hostenv.Release, error) { return hostenv.Release{Tag: "b5001"}, nil }
	if v := check("check"); obj(v["pending"])["llama.cpp"] != "b5001" {
		t.Fatal("silenced another release", v)
	}
	s.forgetUpdate("llama.cpp", "b5000")
	if v := agentAPI(t, s, "GET", base, nil, 200); obj(v["llama_updates"])["llama.cpp"] != "b5001" {
		t.Fatal(v)
	}
	s.forgetUpdate("llama.cpp", "b5001")
	if v := agentAPI(t, s, "GET", base, nil, 200); len(obj(v["llama_updates"])) > 0 {
		t.Fatal(v)
	}
}

func TestReportedUpdateBundle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX version fixture")
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("BQTRAIN_LLAMA_CPP_BACKEND", "")
	s := testService(t)
	dir := join(s.root, "llama.cpp")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	script := []byte("#!/bin/sh\necho 'version: 8000'\n")
	for k, v := range map[string][]byte{"llama-server": script, ".bq-version": []byte("b7000")} {
		if err := os.WriteFile(join(dir, k), v, 0700); err != nil {
			t.Fatal(err)
		}
	}
	b := cardArchive(t, map[string][]byte{"llama-server": script})
	calls := atomic.Int32{}
	mirror := httptest.NewServer(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.Write(b) }),
	)
	defer mirror.Close()
	s.fetchLatest = func(context.Context) (hostenv.Release, error) {
		return hostenv.Release{
			Tag:   "b8000",
			Notes: "fixture only",
			Asset: hostenv.Asset{
				URL:    mirror.URL,
				Size:   int64(len(b)),
				Name:   "fixture.zip",
				Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(b)),
			},
		}, nil
	}
	const base = "settings/engine-reminders"
	ask := agentAPI(t, s, "POST", base, M{"action": "check"}, 200)
	if obj(obj(ask["llama_details"])["llama.cpp"])["notes"] != "fixture only" || calls.Load() > 0 {
		t.Fatal(ask)
	}
	// Simulate an audio runtime being removed after an update check. Never
	// install a real speech engine. The first component must remain active.
	data := obj(s.get(reminderKey, nil))
	data["audio_updates"] = M{"audio.cpp": "absent"}
	data["audio_details"] = M{"audio.cpp": M{"latest_tag": "absent", "installed_tag": "gone", "generation": "missing"}}
	if err := s.set(reminderKey, data); err != nil {
		t.Fatal(err)
	}
	v := agentAPI(
		t,
		s,
		"POST",
		base,
		M{"action": "apply", "confirmed": true, "versions": M{"audio.cpp": "absent", "llama.cpp": "b8000"}},
		200,
	)
	if v["engine"] != updateBundle {
		t.Fatal(v)
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.Busy() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	result := agentAPI(t, s, "GET", base, nil, 200)
	if obj(result["job"])["state"] != "failed" || obj(result["audio_updates"])["audio.cpp"] != "absent" ||
		len(obj(result["llama_updates"])) != 0 ||
		calls.Load() != 1 {
		t.Fatal(result, calls.Load())
	}
	if old := hostenv.PreviousLlama(s.root); old == nil || old.Tag != "b7000" {
		t.Fatal(old)
	}
}
