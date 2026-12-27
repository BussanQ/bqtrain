package native

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestLocalScratchTools(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	if e := putThread(s.db, M{"id": "test", "modelType": "base", "title": "scratch", "createdAt": now()}); e != nil {
		t.Fatal(e)
	}
	req := M{
		"thread_id":     "test",
		"session_id":    "test",
		"sandbox_level": "high",
		"enabled_tools": []any{"edit_file", "python", "terminal"},
	}
	if _, e := desktopTools(s.db, req, true); e == nil {
		t.Fatal("code enabled for unattended job")
	}
	tools, e := desktopTools(s.db, req, false)
	if e != nil {
		t.Fatal(e)
	}
	if tools["terminal"].allow {
		t.Fatal("no confirmation")
	}
	if _, _, e = s.runCode(t.Context(), tools["edit_file"], M{"filename": "../outside", "content": "error"}, 256); e == nil {
		t.Fatal("path traversal")
	}
	if _, _, e = s.runCode(t.Context(), tools["edit_file"], M{"filename": "test.txt", "content": "ok"}, 256); e != nil {
		t.Fatal(e)
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if _, e := os.Stat("/usr/bin/sandbox-exec"); e != nil {
		t.Skip("no macOS sandbox")
	}
	for name, args := range map[string]M{"python": {"code": "print(open('test.txt').read())"}, "terminal": {"command": "cat test.txt"}} {
		text, _, e := s.runCode(t.Context(), tools[name], args, 4096)
		if e != nil || strings.TrimSpace(text) != "ok" {
			t.Fatalf("%s: %s %v", name, text, e)
		}
	}

	sentinel := join(s.root, "outside")
	if e := os.WriteFile(sentinel, []byte("not-for-tools"), 0600); e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{sentinel, "/System/Volumes/Data" + sentinel} {
		text, _, _ := s.runCode(t.Context(), tools["python"], M{"code": fmt.Sprintf("print(open(%q).read())", path)}, 4096)
		if strings.Contains(text, "not-for-tools") {
			t.Fatal("read outside scratch")
		}
		_, _, _ = s.runCode(t.Context(), tools["terminal"], M{"command": fmt.Sprintf("echo changed > %q", path)}, 4096)
	}
	if b, e := os.ReadFile(sentinel); e != nil || string(b) != "not-for-tools" {
		t.Fatal("write outside scratch")
	}
}
