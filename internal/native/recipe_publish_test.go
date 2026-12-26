package native

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type publishTransport func(*http.Request) (*http.Response, error)

func (f publishTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRecipePublishProtocol(t *testing.T) {
	s := testService(t)
	cfg := M{"columns": []M{{"column_type": "expression", "name": "body", "expr": "训练内容"}}}
	job := recipeStart(t, s, cfg, M{"rows": 3, "execution_type": "full", "run_config": M{"buffer_size": 1}})
	path := str(recipeWait(t, s, job, "completed"), "artifact_path")
	dir, err := s.recipeDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	files, err := recipeShards(dir, "")
	if err != nil || len(files) != 3 {
		t.Fatal(err, files)
	}
	data, err := os.ReadFile(join(path, files[0]))
	if err != nil {
		t.Fatal(err)
	}
	var basic, parts bytes.Buffer
	var batches, verified, commits, complete int
	const auth = "Bearer test-write-only"
	const api = "/api/datasets/org/demo"
	storage := "https://test-upload.hf.co"
	client := &http.Client{Transport: publishTransport(func(r *http.Request) (*http.Response, error) {
		var body []byte
		if r.Body != nil {
			body, _ = io.ReadAll(r.Body)
			r.Body.Close()
		}
		if r.URL.Host == "huggingface.co" {
			if r.Header.Get("Authorization") != auth {
				t.Error("missing hub authorization")
			}
		} else if r.URL.Host != "test-upload.hf.co" || r.Header.Get("Authorization") != "" || bytes.Contains(body, []byte("test-write-only")) {
			t.Error("untrusted upload or leaked credential")
		}
		var req M
		json.Unmarshal(body, &req)
		reply := M{}
		switch r.URL.Path {
		case "/api/repos/create":
			if req["name"] != "demo" || req["organization"] != "org" || req["private"] != true || req["type"] != "dataset" {
				t.Fatal(req)
			}
		case api + "/preupload/main":
			input := list(req["files"])
			for i, raw := range input {
				row := obj(raw)
				if !strings.HasPrefix(str(row, "path"), "data/") || str(row, "sample") == "" {
					t.Fatal(row)
				}
				row["uploadMode"] = []string{"regular", "lfs", "lfs"}[i]
			}
			reply["files"] = input
		case "/datasets/org/demo.git/info/lfs/objects/batch":
			batches++
			if r.Header.Get("Content-Type") != lfsContent {
				t.Error("wrong LFS protocol")
			}
			row := obj(list(req["objects"])[0])
			if row["oid"] != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal("unexpected hash")
			}
			action := M{"href": storage + "/single"}
			if batches == 2 {
				action = M{"href": storage + "/complete", "header": M{"chunk_size": fmt.Sprint((num(row, "size") + 1) / 2), "1": storage + "/part-1", "2": storage + "/part-2"}}
			}
			row["actions"] = M{"upload": action, "verify": M{"href": recipeHub + "/verify"}}
			reply["objects"] = []M{row}
		case "/single":
			basic.Write(body)
		case "/part-1", "/part-2":
			parts.Write(body)
		case "/complete":
			complete++
			if len(list(req["parts"])) != 2 || obj(list(req["parts"])[0])["etag"] == nil {
				t.Fatal(req)
			}
		case "/verify":
			verified++
		case api + "/commit/main":
			commits++
			if r.Header.Get("Content-Type") != "application/x-ndjson" || bytes.Count(body, []byte("\n")) != 5 || bytes.Count(body, []byte("lfsFile")) != 2 || bytes.Contains(body, []byte(s.root)) {
				t.Fatal("invalid commit manifest")
			}
			reply["commitOid"] = "stubbed"
		default:
			t.Fatalf("unexpected URL %v", r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Etag": []string{"part-tag"}}, Body: io.NopCloser(strings.NewReader(encode(reply)))}, nil
	})}
	p := recipePublisher{ctx: t.Context(), client: client, dir: dir, allowed: s.owner, repo: "org/demo", token: "test-write-only"}
	if e := p.upload("数据集说明", true); e != nil {
		t.Fatal(e)
	}
	if batches != 2 || verified != 2 || commits != 1 || complete != 1 || !bytes.Equal(data, basic.Bytes()) || !bytes.Equal(data, parts.Bytes()) {
		t.Fatal(batches, verified, commits, complete, basic.Len(), parts.Len())
	}
	for _, addr := range []string{"https://foreign.invalid", "http://test-upload.hf.co", "https://user@test-upload.hf.co", "https://huggingface.co.example.invalid"} {
		if _, e := p.send("PUT", addr, "", nil, 0, false); e == nil {
			t.Fatal("untrusted target", addr)
		}
	}
	if _, e := p.send("PUT", storage+"/single", "", nil, 0, true); e == nil {
		t.Fatal("credential sent to storage host")
	}
}

func TestRecipePrivatePublishBoundary(t *testing.T) {
	s := testService(t)
	j := recipeStart(t, s, M{"columns": []M{{"column_type": "expression", "name": "v", "expr": "ok"}}}, M{"rows": 1, "execution_type": "full"})
	path := str(recipeWait(t, s, j, "completed"), "artifact_path")
	dir, err := s.recipeDirectory(path)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	client := &http.Client{Transport: publishTransport(func(r *http.Request) (*http.Response, error) {
		status := 200
		if r.URL.Path == "/api/repos/create" {
			status = 409
		} else if r.URL.Path != "/api/datasets/owner/demo" || r.Method != "GET" {
			t.Fatal("attempted public write")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(encode(M{"private": false})))}, nil
	})}
	p := recipePublisher{ctx: t.Context(), client: client, dir: dir, allowed: s.owner, repo: "owner/demo", token: "test"}
	if err := p.upload("demo", true); err == nil || !strings.Contains(err.Error(), "私有") {
		t.Fatal(err)
	}
}
