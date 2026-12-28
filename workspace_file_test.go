package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceFileCommands(t *testing.T) {
	for _, file := range []string{"code.js", "photo.png.lnk", "file.html", "start.exe", "run.app", "application.desktop", "video.m3u8", "x.svg", "x.url", "script.command", "foo.txt "} {
		if openableWorkspaceFile(file, 0600) {
			t.Fatal(file)
		}
	}
	if !openableWorkspaceFile("picture.PNG", 0600) || openableWorkspaceFile("exec.txt", 0700) ||
		openableWorkspaceFile("link.png", os.ModeSymlink) {
		t.Fatal("regular files only")
	}
	name := filepath.Join(t.TempDir(), "-- 你好 $42, file.txt")
	for _, platform := range []string{"darwin", "windows", "linux"} {
		for _, reveal := range []bool{false, true} {
			c := workspaceFileCommand(platform, name, reveal)
			want := name
			if platform == "linux" && reveal {
				want = filepath.Dir(name)
			}
			if c.Args[len(c.Args)-1] != want {
				t.Fatal(c.Args)
			}
			if platform != "linux" && reveal && len(c.Args) != 3 {
				t.Fatal(c.Args)
			}
		}
	}
	if _, e := new(App).WorkspaceFile("open", "thread", "", "file"); e == nil {
		t.Fatal("inactive session")
	}
}
