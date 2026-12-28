package native

import (
	"encoding/binary"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Header-only fixtures. No inference engine is entered by these tests.
func dropFixture() string {
	data := make([]byte, 24)
	copy(data, "GGUF")
	binary.LittleEndian.PutUint32(data[4:], 3)
	binary.LittleEndian.PutUint64(data[8:], 1)
	return string(data)
}

const modelDropPath = "models/gguf-drop"

func TestDroppedGGUFDesktop(t *testing.T) {
	s := testService(t)
	dir := t.TempDir()
	a, b := join(dir, "test-q5-00001-of-00002.gguf"), join(dir, "test-q5-00002-of-00002.gguf")
	call := func(paths []string, desktop, remote bool, status int) M {
		t.Helper()
		req := httptest.NewRequest("POST", "/api/"+modelDropPath, strings.NewReader(encode(M{"paths": paths})))
		req.Header.Set("Content-Type", "application/json")
		rec := workspaceCall(t, s, WithClientLocation(req, desktop, remote), status)
		var result M
		if e := json.Unmarshal(rec.Body.Bytes(), &result); e != nil {
			t.Fatal(e)
		}
		return result
	}
	write := func(path, content string) {
		if e := os.WriteFile(path, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(b, dropFixture())
	call([]string{b}, true, false, 400)
	write(a, dropFixture())
	call([]string{a}, false, false, 400)
	call([]string{a}, true, true, 400)
	call([]string{a, b, b}, true, false, 400)
	call([]string{a, "other.gguf"}, true, false, 400)
	call([]string{a, join(dir, "extra.gguf")}, true, false, 400)
	row := call([]string{b}, true, false, 200)
	if row["path"] != a || row["uploaded"] != false || num(row, "parts") != 2 || num(row, "size") != 48 ||
		str(row, "stamp") == "" {
		t.Fatal(row)
	}
	write(b, dropFixture()+"changed")
	if call([]string{b, a}, true, false, 200)["stamp"] == row["stamp"] {
		t.Fatal("unchanged stamp")
	}
	out := workspaceRequest(t, s, "POST", "inference/load", M{"model_path": a, "expected_gguf_stamp": row["stamp"]}, 400)
	if !strings.Contains(encode(out), "拖入的模型已变化") {
		t.Fatal(out)
	}
	if count, loading := s.ModelState(); count != 0 || loading {
		t.Fatal("load attempted")
	}
}

func TestDroppedGGUFUpload(t *testing.T) {
	s := testService(t)
	upload := modelDropPath + "?upload=confirmed"
	file := dropFixture()
	a, b := "test-00001-of-00002.gguf", "test-00002-of-00002.gguf"
	workspaceUpload(t, s, modelDropPath, "files", map[string]string{a: file}, nil, 400)
	for _, files := range []map[string]string{{"hello.gguf": "not a model"}, {"hello.gguf": strings.Repeat("X", 24)}, {"adapter.gguf": file}, {"not.txt": file}, {a: file}, {"a.gguf": file, "b.gguf": file}, {a: file, b: strings.Repeat("0", 24)}} {
		workspaceUpload(t, s, upload, "files", files, nil, 400)
	}
	if e := s.set("max_upload_size_mb", 1); e != nil {
		t.Fatal(e)
	}
	workspaceUpload(t, s, upload, "files", map[string]string{"big.gguf": file + strings.Repeat("X", 1<<20)}, nil, 400)
	root := join(s.root, workspaceDir, "models")
	if names, e := os.ReadDir(root); e != nil || len(names) != 0 {
		t.Fatal("partial files", names, e)
	}
	row := workspaceUpload(t, s, upload, "files", map[string]string{b: file, a: file}, nil, 200)
	if row["uploaded"] != true || row["name"] != a || num(row, "parts") != 2 {
		t.Fatal(row)
	}
	path := str(row, "path")
	v, stamp, e := droppedGGUF([]string{path})
	if e != nil || v.partial || stamp != row["stamp"] || !strings.HasPrefix(path, root+string(os.PathSeparator)) {
		t.Fatal(row, e)
	}
	next := workspaceUpload(t, s, upload, "files", map[string]string{a: file, b: file}, nil, 200)
	if path == next["path"] {
		t.Fatal("overwritten")
	}
}
