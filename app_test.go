package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestColdNavigation(t *testing.T) {
	a := newApp(t.TempDir())
	for _, raw := range []string{"https://models/", "bqtrain://user@chat", "bqtrain://invalid", "bqtrain://chat/extra"} {
		a.deepLink(raw)
		if a.pendingPage != "" {
			t.Fatal("unexpected navigation", raw)
		}
	}
	a.deepLink("bqtrain://train?dataset=synthetic&model=bq%2Fmini&start=1&trust_remote_code=1")
	if a.pendingPage != "train" || a.pendingParams["dataset"] != "synthetic" || a.pendingParams["model"] != "bq/mini" || len(a.pendingParams) != 2 {
		t.Fatal("cold navigation should only include permitted parameters")
	}
	a.reopen([]string{"BQTrain"})
	if a.pendingPage != "train" || a.pendingParams["model"] != "bq/mini" {
		t.Fatal("relaunch must preserve the current page")
	}
	a.reopen([]string{"BQTrain", "bqtrain://settings?tab=diagnostics"})
	if a.pendingPage != "settings" || a.pendingParams["tab"] != "diagnostics" {
		t.Fatal("explicit relaunch link was ignored")
	}
}

func TestConfigPreflight(t *testing.T) {
	a := newApp(t.TempDir())
	before := a.State()
	for _, invalid := range []hostenv.Config{{Python: "missing"}, {LlamaDir: t.TempDir()}} {
		if err := a.ValidateConfig(invalid); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	if err := a.ValidateConfig(hostenv.Config{ShareHub: true}); err != nil {
		t.Fatal(err)
	}
	if after := a.State(); before.Config != after.Config || before.Phase != after.Phase {
		t.Fatal("validation changed the active environment")
	}
}

func TestLockedWorkspaceUnchanged(t *testing.T) {
	root := t.TempDir()
	auth := filepath.Join(root, "studio", "auth")
	if e := os.MkdirAll(auth, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(auth, "auth.db"), []byte("unknown authentication database"), 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp(root)
	if l, e := a.startLocal(t.Context(), root, hostenv.Config{}); l != nil || !errors.Is(e, errWorkspaceOwner) {
		t.Fatal(l, e)
	}
	if _, e := os.Stat(filepath.Join(root, "studio", "studio.db")); !os.IsNotExist(e) {
		t.Fatal("locked database was opened")
	}
	if a.gate != nil || a.local != nil {
		t.Fatal("locked workspace activated")
	}
}
