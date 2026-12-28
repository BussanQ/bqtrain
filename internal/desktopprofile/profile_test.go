package desktopprofile

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProfileLifecycle(t *testing.T) {
	for _, initial := range []string{"", `{"entries":[{"id":"older","name":"existing","options":{"a":1}}],"appliedId":"older","extra":"unchanged"}`} {
		dir := t.TempDir()
		meta := filepath.Join(dir, index)
		if initial != "" {
			if e := os.WriteFile(meta, []byte(initial), 0600); e != nil {
				t.Fatal(e)
			}
		}
		old, e := Inspect(dir)
		if e != nil || old.Linked {
			t.Fatal(e)
		}
		if e = Link(dir, old.Revision, "http://127.0.0.1:8710", "session-secret", "fixture"); e != nil {
			t.Fatal(e)
		}
		now, e := Inspect(dir)
		if e != nil || !now.Linked || now.Revision == old.Revision {
			t.Fatal(e)
		}
		current, _ := os.ReadFile(meta)
		if strings.Contains(string(current), "session-secret") {
			t.Fatal("embedded credential in index")
		}
		if e = Restore(dir, old.Revision); !errors.Is(e, ErrChange) {
			t.Fatal("stale restore")
		}
		if e = Restore(dir, now.Revision); e != nil {
			t.Fatal(e)
		}
		files, _ := os.ReadDir(dir)
		if initial == "" && len(files) != 0 || initial != "" && len(files) != 1 {
			t.Fatal("files left behind")
		}
		if initial != "" {
			got, e := os.ReadFile(meta)
			var doc Object
			if e != nil || json.Unmarshal(got, &doc) != nil || doc["appliedId"] != "older" ||
				doc["extra"] != "unchanged" ||
				len(doc["entries"].([]any)) != 1 {
				t.Fatal(string(got), e)
			}
		}
	}
}
func TestProfileConcurrency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, index)
	state, _ := Inspect(dir)
	if e := os.WriteFile(path, []byte(`{"appliedId":"one","entries":[]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := Link(dir, state.Revision, "http://127.0.0.1:9001", "session", "model"); !errors.Is(e, ErrChange) {
		t.Fatal(e)
	}
	state, _ = Inspect(dir)
	if e := Link(dir, state.Revision, "http://127.0.0.1:9001", "session", "model"); e != nil {
		t.Fatal(e)
	}
	var doc Object
	b, _ := os.ReadFile(path)
	if e := json.Unmarshal(b, &doc); e != nil {
		t.Fatal(e)
	}
	doc["appliedId"] = "new-choice"
	doc["entries"] = append(doc["entries"].([]any), Object{"id": "new-choice", "name": "my new profile"})
	b, _ = json.Marshal(doc)
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	if e := Restore(dir, ""); e != nil {
		t.Fatal(e)
	}
	current, _ := os.ReadFile(path)
	if json.Unmarshal(current, &doc) != nil || doc["appliedId"] != "new-choice" || len(doc["entries"].([]any)) != 1 {
		t.Fatal(string(current))
	}
}
func TestProfileRefusals(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, index)
	for _, bad := range []string{"", `{"entries":"invalid"}`, `{"entries":["invalid"]}`, "not json"} {
		if e := os.WriteFile(path, []byte(bad), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := Inspect(dir); e == nil {
			t.Fatal("accepted malformed index")
		}
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	state, _ := Inspect(dir)
	if e := Link(dir, state.Revision, "http://127.0.0.1:3344", "token", "model"); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(path)
	var doc Object
	if json.Unmarshal(b, &doc) != nil {
		t.Fatal("missing metadata")
	}
	profile := filepath.Join(dir, doc["appliedId"].(string)+".json")
	if e := os.WriteFile(profile, []byte("edited"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := Restore(dir, ""); e == nil {
		t.Fatal("removed edited file")
	}
}
