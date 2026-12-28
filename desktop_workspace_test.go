package main

import (
	"os"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestDesktopWorkspaceChoice(t *testing.T) {
	home := t.TempDir()
	for k, v := range map[string]string{"HOME": home, "USERPROFILE": home, "APPDATA": filepath.Join(home, "appdata"), "XDG_CONFIG_HOME": filepath.Join(home, "settings"), "BQTRAIN_HOME": ""} {
		t.Setenv(k, v)
	}
	base, e := hostenv.Root()
	if e != nil {
		t.Fatal(e)
	}
	app := newApp(base)
	if v := app.WorkspaceLocation(); v.Next != base || v.Managed || v.Warning != "" {
		t.Fatal(v)
	}
	for _, dir := range []string{home, filepath.Dir(home), filepath.Join(home, ".unsloth", "studio"), filepath.Join(home, "private")} {
		if e = os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if filepath.Base(dir) == "private" {
			if e = os.WriteFile(filepath.Join(dir, "report"), []byte("kept"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		if e = saveDesktopWorkspace(dir); e == nil {
			t.Fatal("invalid directory", dir)
		}
	}
	selected := filepath.Join(home, "user space")
	if e = os.Mkdir(selected, 0700); e != nil {
		t.Fatal(e)
	}
	if e = saveDesktopWorkspace(selected); e != nil {
		t.Fatal(e)
	}
	canonical, _ := filepath.EvalSymlinks(selected)
	if v := app.WorkspaceLocation(); v.Active != base || v.Next != canonical || v.Managed {
		t.Fatal(v)
	}
	if entries, e := os.ReadDir(selected); e != nil || len(entries) > 0 {
		t.Fatal("wrote to target without switching")
	}
	if e = os.Mkdir(filepath.Join(selected, "workspace"), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(selected, "workspace", "bqtrain.db"), []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	if v, e := desktopWorkspaceChoice(base); e != nil || v.Next != canonical {
		t.Fatal(v, e)
	}
	if e = os.Rename(selected, selected+".offline"); e != nil {
		t.Fatal(e)
	}
	if v, e := desktopWorkspaceChoice(base); e == nil || v.Next != canonical {
		t.Fatal(v, e)
	}
	if _, e = os.Stat(selected); !os.IsNotExist(e) {
		t.Fatal("missing volume recreated")
	}
	if e = saveDesktopWorkspace(""); e != nil {
		t.Fatal(e)
	}
	if v := app.WorkspaceLocation(); v.Next != base || v.Warning != "" {
		t.Fatal(v)
	}
	t.Setenv("BQTRAIN_HOME", selected+".offline")
	if v := app.WorkspaceLocation(); !v.Managed || v.Next != selected+".offline" {
		t.Fatal(v)
	}
	if e = saveDesktopWorkspace(""); e == nil {
		t.Fatal("explicit state overridden")
	}
}

func TestUpdateHandoffArgs(t *testing.T) {
	if awaitPreviousDesktop([]string{"--background"}) != nil ||
		awaitPreviousDesktop([]string{predecessor + "0"}) == nil ||
		awaitPreviousDesktop([]string{predecessor + "invalid"}) == nil {
		t.Fatal("invalid process ID accepted")
	}
}
