package main

import (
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
