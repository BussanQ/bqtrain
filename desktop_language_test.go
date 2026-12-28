package main

import (
	"strings"
	"testing"
)

func TestDesktopTwoLanguages(t *testing.T) {
	a := &App{}
	if a.label("模型库") != "模型库" {
		t.Fatal("initial locale")
	}
	zh := a.trayTitles()
	if e := a.SetLanguage("en"); e != nil {
		t.Fatal(e)
	}
	for i, entry := range a.trayTitles() {
		if i > 0 && entry == zh[i] {
			t.Fatal(entry)
		}
	}
	for _, phase := range []string{"running", "stopped", "installing", "starting", "stopping", "error"} {
		name := menuPhase(State{Phase: phase})
		if title := a.menuTitle(name); title == "" || title == name {
			t.Fatal(phase, title)
		}
	}
	if a.label("继续") != "Continue" || a.label("取消") != "Cancel" || a.label("模型库.txt") != "模型库.txt" ||
		a.menuTitle("媒体训练 · 1 / 100 步") != "Media training · 1 / 100" {
		t.Fatal("labels or data")
	}
	if e := a.SetLanguage("fr"); e == nil || !strings.Contains(a.trayTitles()[8], "Quit") {
		t.Fatal("unsupported language")
	}
	if e := a.SetLanguage("zh-CN"); e != nil || a.trayTitles()[8] != "退出 BQTrain" {
		t.Fatal(e)
	}
}
func TestLinuxPlaybackHint(t *testing.T) {
	if hint := linuxVideoHelp("ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n"); !strings.Contains(
		hint,
		"apt install gstreamer1.0-libav",
	) {
		t.Fatal(hint)
	}
	if hint := linuxVideoHelp("ID_LIKE=debian\nID=arch\n"); !strings.Contains(hint, "pacman") {
		t.Fatal(hint)
	}
	if hint := linuxVideoHelp("ID=unknown\nNAME=debian\nID_LIKE=\"$(command)\"\n"); hint != "" {
		t.Fatal(hint)
	}
}
