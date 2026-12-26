package native

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
)

func TestRecipeIndexedAndLegacyPages(t *testing.T) {
	s := datasetService(t)
	var input strings.Builder
	input.WriteString("id\n")
	for i := range 581 {
		fmt.Fprintln(&input, i)
	}
	seed := datasetPost(t, s, "分页.csv", []byte(input.String()), nil, 200)
	cfg := M{
		"columns":     []M{{"column_type": "expression", "name": "index", "expr": "{{ id }}", "dtype": "int"}},
		"seed_config": M{"source": M{"seed_type": "local", "path": seed}},
		"processors":  []M{{"name": "view", "processor_type": "schema_transform", "template": M{"index": "{{ index }}"}}},
	}
	j := recipeStart(t, s, cfg, M{"execution_type": "full", "rows": 581, "run_config": M{"buffer_size": 200}})
	path := str(recipeWait(t, s, j, "completed"), "artifact_path")
	endpoint := j + "/dataset?"
	testPage := func(request string, offset int, want int) {
		t.Helper()
		page := recipeRequest(t, s, "GET", fmt.Sprintf("%soffset=%d&limit=17", request, offset), nil, 200)
		records := list(page["dataset"])
		if num(page, "total") != 581 || num(page, "offset") != offset || num(page, "limit") != 17 || len(records) != want {
			t.Fatal(page)
		}
		for i, v := range records {
			if num(obj(v), "index") != offset+i {
				t.Fatal(i, offset, v)
			}
		}
	}
	testPage(endpoint, 0, 17)
	testPage(endpoint, 256, 17)
	testPage(endpoint+"processor=view&", 527, 17)
	testPage(endpoint, 579, 2)
	testPage(endpoint, 589, 0)
	if st, err := os.Stat(join(path, "data.idx")); err != nil || st.Size() != 16 {
		t.Fatal(st, err)
	}
	// The sidecar is a cache. A missing/truncated index may not affect results.
	if err := os.WriteFile(join(path, "data.idx"), []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	testPage(endpoint, 512, 17)
	if err := os.Remove(join(path, "data.idx")); err != nil {
		t.Fatal(err)
	}
	testPage(endpoint, 512, 17)

	// Simulate a pre-Go output: only Parquet shards survive. It must be
	// explicitly associated with a completed execution before it is readable.
	legacy := join(s.recipeDatasetsDir(), "recipe_legacy")
	if err := os.Mkdir(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(join(path, "parquet-files"), join(legacy, "parquet-files")); err != nil {
		t.Fatal(err)
	}
	const old = "jobs/old-job"
	query := "artifact_path=" + url.QueryEscape(legacy) + "&"
	endpoint = old + "/dataset?" + query
	recipeRequest(t, s, "GET", endpoint, nil, 400)
	recipeRequest(t, s, "POST", "recipes/import", M{
		"recipes":    []M{{"id": "old", "name": "旧配方", "payload": M{}, "createdAt": 1, "updatedAt": 2}},
		"executions": []M{{"id": "old-run", "recipeId": "old", "jobId": "old-job", "status": "completed", "createdAt": 1, "artifactPath": legacy}},
	}, 200)
	testPage(endpoint, 197, 17)
	testPage(endpoint, 402, 17)
	testPage(endpoint, 580, 1)
	testPage(endpoint, 600, 0)
	recipeRequest(t, s, "GET", endpoint+"processor=view", nil, 400)
	recipeRequest(t, s, "GET", "jobs/another/dataset?"+query, nil, 400)
	recipeRequest(t, s, "GET", old+"/dataset?artifact_path="+url.QueryEscape(path), nil, 400)
	link := recipeRequest(t, s, "GET", old+"/download-url?"+query, nil, 200)
	response := workspaceCall(t, s, httptest.NewRequest("GET", "/api/data-recipe"+str(link, "path"), nil), 200)
	rows := strings.Split(strings.TrimSpace(response.Body.String()), "\n")
	if len(rows) != 581 {
		t.Fatal(len(rows))
	}
	for i, row := range rows {
		var v M
		if err := json.Unmarshal([]byte(row), &v); err != nil || num(v, "index") != i {
			t.Fatal(i, row, err)
		}
	}
}

func TestRecipeSeedRequestBoundary(t *testing.T) {
	s := datasetService(t)
	n := mockDatasetHub(t, s, map[string]string{"train.csv": "id\n1\n"}, nil)
	for _, m := range []M{
		{"dataset_name": fixtureDataset, "hf_token": "temporary"},
		{"dataset_name": fixtureDataset, "hf_token": "a\nb"},
		{"dataset_name": fixtureDataset, "preview_size": 1.5},
	} {
		recipeRequest(t, s, "POST", "seed/inspect", m, 400)
	}
	if n.Load() != 0 {
		t.Fatal("credentialed request to an alternate origin")
	}
	for _, m := range []M{
		{"filename": "demo.csv", "content_base64": "aWQKMQo=", "file_ids": []string{}},
		{"filename": "demo.csv", "content_base64": "aWQKMQo=", "unstructured_chunk_size": 0},
		{"block_id": strings.Repeat("b", 32), "file_ids": []string{"file"}, "file_names": []string{}},
	} {
		recipeRequest(t, s, "POST", "seed/inspect-upload", m, 400)
	}
}
