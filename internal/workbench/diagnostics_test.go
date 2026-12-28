package workbench

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bqtrain/internal/native"
)

func TestDiagnosticJournal(t *testing.T) {
	t.Setenv("BQTRAIN_NO_FILE_LOG", "0")
	root := t.TempDir()
	b := testApp(t, root)
	j := b.journal
	b.log("owner-fixture")
	key := "bq-" + strings.Repeat("1", 48)
	b.Owner.Diagnostic("engine", "test\n"+key+"\nAuthorization: forbidden\nCookie: private")
	for i := 0; i < logChunk+2; i++ {
		j.write("engine", fmt.Sprint(i))
	}
	get := func(path string) M {
		t.Helper()
		w := httptest.NewRecorder()
		b.Desktop(w, httptest.NewRequest("GET", "/api/access/diagnostics?"+path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		var data M
		if e := json.Unmarshal(w.Body.Bytes(), &data); e != nil {
			t.Fatal(e)
		}
		return data
	}
	engine := get("source=engine")
	lines := fmt.Sprint(engine["lines"])
	if engine["more"] != true || strings.Contains(lines, "forbidden") || strings.Contains(lines, key) ||
		strings.Contains(lines, "private") ||
		!strings.Contains(lines, "test") {
		t.Fatal("metadata redaction", engine["more"])
	}
	rest := get("source=engine&session=" + j.session + "&after=256")
	if len(rest["lines"].([]any)) != 6 || rest["more"] != false {
		t.Fatal(rest)
	}
	for i := 0; i < logRetain+1; i++ {
		j.channels["engine"].size = logSize
		j.write("engine", fmt.Sprint("rotate ", i))
	}
	if len(j.files()) != logRetain+1 {
		t.Fatal(j.files())
	}
	w := httptest.NewRecorder()
	b.Desktop(w, httptest.NewRequest("GET", "/api/access/diagnostics.zip", nil))
	z, e := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if e != nil {
		t.Fatal(e, w.Code)
	}
	found := false
	for _, file := range z.File {
		src, e := file.Open()
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(src)
		src.Close()
		if e != nil || bytes.Contains(data, []byte("forbidden")) || bytes.Contains(data, []byte(key)) {
			t.Fatal(file.Name)
		}
		if bytes.Contains(data, []byte("owner-fixture")) {
			found = true
		}
	}
	if !found {
		t.Fatal("missing service log")
	}
	for _, path := range []string{"/api/access/diagnostics", "/api/access/diagnostics.zip"} {
		w = httptest.NewRecorder()
		b.dispatch(w, httptest.NewRequest("GET", path, nil), native.Identity{ID: "member"}, false)
		if w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
	current := j.channels["service"].filename
	b.Close()
	next := openJournal(root)
	defer next.close()
	old, e := next.snapshot(current, "", 0)
	if e != nil || old["current"] != false || !strings.Contains(fmt.Sprint(old["lines"]), "owner-fixture") {
		t.Fatal(e, old)
	}
}

func TestDiagnosticRestrictedFiles(t *testing.T) {
	root := t.TempDir()
	t.Setenv("BQTRAIN_NO_FILE_LOG", "1")
	j := openJournal(root)
	j.write("service", "memory only")
	if _, e := os.Stat(j.path); !os.IsNotExist(e) {
		t.Fatal("file logging was disabled")
	}
	if state, e := j.snapshot("service", "", 0); e != nil || state["disabled"] != true {
		t.Fatal(state, e)
	}
	j.close()
	t.Setenv("BQTRAIN_NO_FILE_LOG", "")
	j = openJournal(root)
	defer j.close()
	path := filepath.Join(root, "not-a-log")
	if e := os.WriteFile(path, []byte("test private file"), 0600); e != nil {
		t.Fatal(e)
	}
	leaf := "bq-engine-20261201T000000.000000000-abcabcabcabcabca.log"
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		target := filepath.Join(j.path, leaf)
		if e := link(path, target); e != nil {
			continue
		}
		for _, id := range []string{leaf, "../not-a-log", path, "invalid.log"} {
			if _, err := j.snapshot(id, "", 0); err == nil {
				t.Fatal("accepted", id)
			}
		}
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
}
