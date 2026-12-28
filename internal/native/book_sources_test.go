package native

import (
	"image"
	"image/color"
	"image/draw"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

func TestBookSources(t *testing.T) {
	s := testService(t)
	dir := t.TempDir()
	t.Setenv("BQTRAIN_RAG_SOURCE_FOLDERS", encode([]string{dir}))
	if e := os.WriteFile(join(dir, "doc.txt"), []byte("备份索引测试"), 0600); e != nil {
		t.Fatal(e)
	}
	api := func(method, path string, payload M) M {
		t.Helper()
		return workspaceRequest(t, s, method, "rag/"+path, payload, 200)
	}
	serverFolders := api("GET", "server-source-folders", nil)
	folders := list(serverFolders["folders"])
	if len(folders) != 1 || strings.Contains(encode(folders), dir) {
		t.Fatal(serverFolders)
	}
	book := str(api("POST", "knowledge-bases", M{"name": "Book"}), "id")
	base := "knowledge-bases/" + book
	workspaceRequest(t, s, "POST", "rag/"+base+"/server-linked-folders", M{"serverFolderId": dir}, 400)
	link := api(
		"POST",
		base+"/server-linked-folders",
		M{"serverFolderId": obj(folders[0])["id"], "name": "source", "background": true},
	)
	path := "linked-folders/" + str(link, "id")
	for end := time.Now().Add(4 * time.Second); ; {
		data := api("GET", "linked-folders?scope_type=knowledge_base&scope_id="+book, nil)
		item := obj(list(data["linkedFolders"])[0])
		if item["status"] == "completed" {
			break
		}
		if time.Now().After(end) || item["status"] != "running" {
			t.Fatal(data)
		}
		time.Sleep(5 * time.Millisecond)
	}
	docs := list(api("GET", base+"/documents", nil)["documents"])
	if len(docs) != 1 || obj(docs[0])["managed"] != true {
		t.Fatal(docs)
	}
	download := api("GET", "documents/"+str(obj(docs[0]), "id")+"/file-url", nil)
	raw := workspaceCall(t, s, httptest.NewRequest("GET", str(download, "url"), nil), 200)
	if raw.Body.String() != "备份索引测试" {
		t.Fatal("download mismatch")
	}
	if e := os.WriteFile(join(dir, "doc.txt"), []byte{0xff, 0x00}, 0600); e != nil {
		t.Fatal(e)
	}
	rebuilt := api("POST", path+"/rebuild", M{})
	if num(rebuilt, "failureCount") != 1 || num(rebuilt, "documentCount") != 1 {
		t.Fatal(rebuilt)
	}
	if len(list(api("POST", "search", M{"kb_id": book, "query": "索引", "mode": "lexical"})["results"])) != 1 {
		t.Fatal("previous index lost")
	}
	t.Setenv("BQTRAIN_RAG_SOURCE_FOLDERS", "")
	if api("POST", path+"/sync", M{})["status"] != "error" {
		t.Fatal("removed folder accessible")
	}
	workspaceCall(t, s, httptest.NewRequest("GET", str(download, "url"), nil), 400)
	api("DELETE", path, nil)
	if len(list(api("GET", base+"/documents", nil)["documents"])) != 0 {
		t.Fatal("stale documents")
	}
}

func TestOCRIngestion(t *testing.T) {
	s := testService(t)
	info := workspaceRequest(t, s, "GET", "rag/ocr", nil, 200)
	if obj(info["ocr"])["available"] != true {
		t.Skip("no local OCR")
	}
	picture := image.NewRGBA(image.Rect(0, 0, 900, 220))
	draw.Draw(picture, picture.Bounds(), image.White, image.Point{}, draw.Src)
	source, e := opentype.Parse(goregular.TTF)
	if e != nil {
		t.Fatal(e)
	}
	face, e := opentype.NewFace(source, &opentype.FaceOptions{Size: 76, DPI: 72, Hinting: font.HintingFull})
	if e != nil {
		t.Fatal(e)
	}
	defer face.Close()
	pen := font.Drawer{Dst: picture, Src: image.NewUniform(color.Black), Face: face, Dot: fixed.P(40, 140)}
	pen.DrawString("PLANET 6748")
	raw, e := encodeMediaPNG(picture)
	if e != nil {
		t.Fatal(e)
	}
	files := map[string]string{"planet.png": string(raw)}
	options := map[string]string{"ocr": "true", "block_id": strings.Repeat("e", 32)}
	result := workspaceUpload(t, s, "rag/ocr", "file", files, options, 200)
	if !strings.Contains(str(result, "text"), "6748") {
		t.Fatal(result)
	}
	note := workspaceUpload(t, s, "rag/extract-text", "file", files, options, 200)
	if note["text"] != result["text"] {
		t.Fatal(note)
	}
	book := agentAPI(t, s, "POST", "rag/knowledge-bases", M{"name": "planet"}, 200)
	workspaceUpload(t, s, "rag/knowledge-bases/"+str(book, "id")+"/documents", "file", files, options, 200)
	hits := agentAPI(t, s, "POST", "rag/search", M{"kb_id": book["id"], "query": "6748", "mode": "lexical"}, 200)
	if len(list(hits["results"])) != 1 {
		t.Fatal(hits)
	}
	added := workspaceUpload(t, s, recipePrefix+"seed/upload-unstructured-file", "file", files, options, 200)
	data := recipeRequest(
		t,
		s,
		"POST",
		"seed/inspect-upload",
		M{"block_id": options["block_id"], "file_ids": []string{str(added, "file_id")}, "preview_size": 1},
		200,
	)
	if !strings.Contains(encode(data["preview_rows"]), "6748") {
		t.Fatal(data)
	}
}
