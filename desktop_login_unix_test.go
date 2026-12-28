//go:build !windows

package main

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoginItemFiles(t *testing.T) {
	root := t.TempDir()
	exe := filepath.Join(root, "Test & Dev 100%", "BQ $App")
	for _, platform := range []string{"darwin", "linux"} {
		path, body, e := loginFile(platform, root, "", exe, root)
		if e != nil || !strings.HasPrefix(path, root) || !strings.Contains(body, "--background") {
			t.Fatal(path, e)
		}
		if platform == "darwin" {
			var parsed struct {
				Dict struct {
					Array []string `xml:"array>string"`
				} `xml:"dict"`
			}
			if e := xml.Unmarshal([]byte(body), &parsed); e != nil || len(parsed.Dict.Array) != 3 ||
				parsed.Dict.Array[0] != exe {
				t.Fatal(parsed, e)
			}
		} else if !strings.Contains(body, "100%%") || !strings.Contains(body, `\\$`) {
			t.Fatal(body)
		}
		if e := writeLoginFile(path, body, true); e != nil {
			t.Fatal(e)
		}
		if e := writeLoginFile(path, body, false); e != nil {
			t.Fatal(e)
		}
		if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
			t.Fatal("login not removed")
		}
		if e := os.WriteFile(path, []byte("user data"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := writeLoginFile(path, body, true); e == nil {
			t.Fatal("overwrote custom autostart")
		}
		if e := writeLoginFile(path, body, false); e == nil {
			t.Fatal("removed unowned file")
		}
	}
	if _, _, err := loginFile("linux", root, "", exe+"\nuser", root); err == nil {
		t.Fatal("line break accepted")
	}
}
