package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDesktopPreferences(t *testing.T) {
	root := t.TempDir()
	t.Setenv("BQTRAIN_DESKTOP_PORT", "")
	t.Setenv("BQTRAIN_RENDERING", "")
	app := newApp(root)
	next := app.DesktopSettings().Saved
	if next.Login || next.Port != 0 || next.Rendering != "auto" {
		t.Fatal(next)
	}
	for _, port := range []int{-1, 500, 6000, 65516} {
		next.Port = port
		if next.validate() == nil {
			t.Fatal("invalid port accepted", port)
		}
	}
	next.Port = 23162
	next.HideDock = true
	next.MenuBar = false
	if next.validate() == nil {
		t.Fatal("unreachable app")
	}
	next.HideDock = false
	next.CloseToTray = runtime.GOOS != "darwin"
	next.Rendering = "off"
	b, _ := json.Marshal(next)
	if err := os.WriteFile(filepath.Join(root, desktopConfig), b, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BQTRAIN_DESKTOP_PORT", "23347")
	t.Setenv("BQTRAIN_RENDERING", "auto")
	app = newApp(root)
	state := app.DesktopSettings()
	if state.Saved != next || !state.FixedRendering || !state.FixedPort || app.desktopPort() != 23347 || state.Restart {
		t.Fatal(state)
	}
	if _, e := app.SaveDesktopSettings(next); e == nil {
		t.Fatal("must not create OS integration without UI")
	}
}
