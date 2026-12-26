package native

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/parquet-go/parquet-go"
)

const fixtureDataset = "demo/qa"
const fixtureDatasetRev = "bfc8456f43492834b71bb0a4bab409ac58c913b6"

func mockDatasetHub(t *testing.T, s *Service, data map[string]string, fileHandler func(http.ResponseWriter, *http.Request, string) bool) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	files := []M{}
	for name, contents := range data {
		files = append(files, M{"rfilename": name, "size": len(contents), "blobId": fmt.Sprintf("%x", sha256.Sum256([]byte(contents)))})
	}
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.URL.Path == "/api/datasets/"+fixtureDataset && r.URL.Query().Get("blobs") == "true" {
			respond(w, 200, M{"siblings": files, "sha": fixtureDatasetRev})
			return
		}
		name, ok := strings.CutPrefix(r.URL.Path, "/datasets/"+fixtureDataset+"/resolve/"+fixtureDatasetRev+"/")
		value, found := data[name]
		if !ok || !found {
			t.Errorf("unexpected request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		if fileHandler != nil && fileHandler(w, r, name) {
			return
		}
		http.ServeContent(w, r, name, time.Unix(0, 0), strings.NewReader(value))
	}))
	t.Cleanup(h.Close)
	if err := s.set("hub_hf_endpoint", h.URL); err != nil {
		t.Fatal(err)
	}
	return &n
}

func datasetJob(t *testing.T, s *Service, repo string) *download {
	t.Helper()
	s.mu.Lock()
	job := s.datasets.jobs[repo+":"]
	s.mu.Unlock()
	if job == nil {
		t.Fatal("no dataset job")
	}
	return job
}

func datasetFinished(t *testing.T, s *Service, repo, want string) {
	t.Helper()
	select {
	case <-datasetJob(t, s, repo).done:
	case <-time.After(10 * time.Second):
		t.Fatal("download did not finish")
	}
	q := "?repo_id=" + repo
	for _, endpoint := range []string{"download-status", "download-progress"} {
		got := datasetCall(t, s, "GET", endpoint+q, nil, 200)
		if got["state"] != want {
			t.Fatalf("%s got %v", endpoint, got)
		}
		if want == "complete" && endpoint == "download-progress" &&
			(got["progress"] != float64(1) || got["completed_bytes"] != got["expected_bytes"] || got["complete_on_disk"] != true) {
			t.Fatal(got)
		}
	}
}

func TestDatasetHubToRecipeAndDelete(t *testing.T) {
	s := datasetService(t)
	files := map[string]string{
		"README.md":          "---\nconfigs:\n- config_name: zh\n  data_files:\n  - split: train\n    path: sample/**/*.jsonl\n  - split: exam\n    path: other/held-out.csv\n---\n",
		"sample/a.jsonl":     `{"question":"一加一","answer":"二"}`,
		"sample/d/b.jsonl":   `{"question":"一加二","answer":"三"}`,
		"other/held-out.csv": "question,answer\n题目,答案\n",
	}
	calls := mockDatasetHub(t, s, files, nil)
	payload := M{"dataset_name": fixtureDataset, "subset": "zh", "train_split": "exam"}
	options := list(datasetCall(t, s, "POST", "hub-options", payload, 200)["splits"])
	if len(options) != 2 || str(obj(options[0]), "config") != "zh" || str(obj(options[1]), "split") != "exam" {
		t.Fatal(options)
	}
	preview := datasetCall(t, s, "POST", "check-format", payload, 200)
	if num(preview, "total_rows") != 1 || obj(list(preview["preview_samples"])[0])["question"] != "题目" {
		t.Fatal(preview)
	}
	key := s.datasetSeedPath(fixtureDataset, "zh", "train")
	rows, fields, err := s.datasetSeed(t.Context(), key, "", "", 2)
	if err != nil || len(rows) != 2 || rows[1]["answer"] != "三" || !slices.Equal(fields, []string{"question", "answer"}) {
		t.Fatal(rows, fields, err)
	}
	plan := datasetCall(t, s, "GET", "transport-status?plan=true&repo_id="+fixtureDataset, nil, 200)
	if plan["revision"] != fixtureDatasetRev || num(plan, "file_count") != 4 || num(plan, "expected_bytes") == 0 {
		t.Fatal(plan)
	}
	start := datasetCall(t, s, "POST", "download", M{"repo_id": fixtureDataset, "revision": plan["revision"], "hub_source": plan["hub_source"], "transport_mode": "auto"}, 202)
	if start["accepted"] != true || start["state"] != "running" {
		t.Fatal(start)
	}
	datasetFinished(t, s, fixtureDataset, "complete")
	history := list(datasetCall(t, s, "GET", "active-downloads?history=true", nil, 200)["history"])
	if len(history) != 1 || obj(history[0])["repo_id"] != fixtureDataset {
		t.Fatal(history)
	}
	if models := datasetRequest(t, s, httptest.NewRequest("GET", "/api/hub/active-downloads?history=true", nil), 200); len(list(models["history"])) != 0 {
		t.Fatal("dataset in model history", models)
	}
	cached := list(datasetCall(t, s, "GET", "cached", nil, 200)["cached"])
	if len(cached) != 1 || obj(cached[0])["partial"] != false || obj(cached[0])["repo_id"] != fixtureDataset {
		t.Fatal(cached)
	}
	cache, load := str(obj(cached[0]), "cache_path"), str(obj(cached[0]), "load_cache_path")
	if cache != join(s.cache(), datasetFolder(fixtureDataset)) || load != join(cache, "snapshots", fixtureDatasetRev) {
		t.Fatal(cache, load)
	}
	remoteCount := calls.Load()
	// Reopen after clearing the in-memory job, as on application restart.
	s.mu.Lock()
	delete(s.datasets.jobs, downloadKey(fixtureDataset, "", true))
	s.mu.Unlock()
	disk := datasetCall(t, s, "GET", "download-progress?repo_id="+fixtureDataset, nil, 200)
	if disk["state"] != "idle" || disk["complete_on_disk"] != true || disk["completed_bytes"] != plan["expected_bytes"] {
		t.Fatal(disk)
	}
	payload["local_path"] = load
	payload["prefer_local_cache"] = true
	if opts := datasetCall(t, s, "POST", "local-options", payload, 200); len(list(opts["splits"])) != 2 || opts["cache_available"] != true {
		t.Fatal(opts)
	}
	local := datasetCall(t, s, "POST", "check-format", payload, 200)
	if local["detected_format"] != preview["detected_format"] || encode(local["preview_samples"]) != encode(preview["preview_samples"]) {
		t.Fatal(local)
	}
	seed := str(local, "resolved_path")
	if !strings.Contains(seed, "cache=") {
		t.Fatal(seed)
	}
	rows, _, err = s.datasetSeed(t.Context(), seed, "", "", 0)
	if err != nil || len(rows) != 1 || rows[0]["answer"] != "答案" {
		t.Fatal(rows, err)
	}
	rows, _, err = s.datasetSeed(t.Context(), "datasets/"+fixtureDataset+"/**/*.jsonl", "", "", 0)
	if err != nil || len(rows) != 2 {
		t.Fatal(rows, err)
	}
	rows, _, err = s.datasetSeed(t.Context(), key, "", "", 1)
	if err != nil || len(rows) != 1 || rows[0]["answer"] != "二" {
		t.Fatal(rows, err)
	}
	payload["local_path"] = filepath.Dir(cache)
	datasetCall(t, s, "POST", "check-format", payload, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": load}, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": "demo/other", "cache_path": cache}, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": cache}, 200)
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if disk := datasetCall(t, s, "GET", "download-progress?repo_id="+fixtureDataset, nil, 200); disk["complete_on_disk"] == true {
		t.Fatal("history claims deleted cache exists", disk)
	}
	if _, _, err := s.datasetSeed(t.Context(), seed, "", "", 1); err == nil {
		t.Fatal("stale cache path unexpectedly reused")
	}
	if calls.Load() != remoteCount {
		t.Fatal("offline operation contacted hub")
	}
	datasetCall(t, s, "DELETE", "download-history", nil, 200)
	if len(list(datasetCall(t, s, "GET", "active-downloads?history=true", nil, 200)["history"])) != 0 {
		t.Fatal("history not cleared")
	}
}

func TestDatasetCancellationAndResume(t *testing.T) {
	s := datasetService(t)
	started := make(chan struct{})
	aborted := make(chan struct{})
	var first atomic.Bool
	var rangeSeen atomic.Bool
	file := strings.Repeat("{\"text\":\"test\"}\n", 10000)
	mockDatasetHub(t, s, map[string]string{"train.jsonl": file}, func(w http.ResponseWriter, r *http.Request, name string) bool {
		if first.CompareAndSwap(false, true) {
			w.Header().Set("Content-Length", fmt.Sprint(len(file)))
			w.Write([]byte(file[:4096]))
			w.(http.Flusher).Flush()
			close(started)
			<-r.Context().Done()
			close(aborted)
			return true
		}
		if r.Header.Get("Range") != "" {
			rangeSeen.Store(true)
		}
		return false
	})
	body := M{"repo_id": fixtureDataset}
	result := datasetCall(t, s, "POST", "download", body, 202)
	defer func() {
		s.mu.Lock()
		if job := s.datasets.jobs[fixtureDataset+":"]; job != nil {
			job.cancel()
		}
		s.mu.Unlock()
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("download not started")
	}
	for end := time.Now().Add(5 * time.Second); ; {
		state := datasetCall(t, s, "GET", "download-progress?repo_id="+fixtureDataset, nil, 200)
		if num(state, "downloaded_bytes") > 0 {
			break
		}
		if time.Now().After(end) {
			t.Fatal(state)
		}
		time.Sleep(time.Millisecond)
	}
	if !s.datasetsBusy() || !s.Busy() {
		t.Fatal("active dataset missing from Busy")
	}
	if active := list(datasetCall(t, s, "GET", "active-downloads", nil, 200)["downloads"]); len(active) != 1 {
		t.Fatal(active)
	}
	attached := datasetCall(t, s, "POST", "download", body, 202)
	if attached["attached"] != true || attached["generation"] != result["generation"] {
		t.Fatal(attached)
	}
	alias := datasetCall(t, s, "POST", "download", M{"repo_id": strings.ToUpper(fixtureDataset)}, 202)
	if alias["attached"] != true || alias["generation"] != result["generation"] {
		t.Fatal("repository casing started a second download", alias)
	}
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": join(s.cache(), datasetFolder(fixtureDataset))}, 400)
	datasetCall(t, s, "POST", "download/cancel", M{"repo_id": fixtureDataset, "generation": 0}, 400)
	datasetCall(t, s, "POST", "download/cancel", M{"repo_id": fixtureDataset, "generation": result["generation"]}, 202)
	datasetFinished(t, s, fixtureDataset, "cancelled")
	select {
	case <-aborted:
	case <-time.After(time.Second):
		t.Fatal("request not cancelled")
	}
	if status := datasetCall(t, s, "GET", "transport-status?repo_id="+fixtureDataset, nil, 200); status["resumable"] != true {
		t.Fatal(status)
	}
	cache := list(datasetCall(t, s, "GET", "cached", nil, 200)["cached"])
	if len(cache) != 1 || obj(cache[0])["partial"] != true || obj(cache[0])["partial_resumable"] != true {
		t.Fatal(cache)
	}
	next := datasetCall(t, s, "POST", "download", body, 202)
	if next["generation"] == result["generation"] {
		t.Fatal(next)
	}
	datasetFinished(t, s, fixtureDataset, "complete")
	if !rangeSeen.Load() {
		t.Fatal("missing range resume")
	}
	if data, err := os.ReadFile(join(s.cache(), datasetFolder(fixtureDataset), "snapshots", fixtureDatasetRev, "train.jsonl")); err != nil || string(data) != file {
		t.Fatal("resume corrupted file", err)
	}
}

func TestDatasetLegacyBlobSafety(t *testing.T) {
	s := datasetService(t)
	base := join(s.cache(), datasetFolder(fixtureDataset))
	snap := join(base, "snapshots", fixtureDatasetRev)
	if err := os.MkdirAll(snap, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(join(base, "blobs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(base, "blobs", "data"), []byte(`{"text":"ok"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../blobs/data", join(snap, "train.jsonl")); err != nil {
		t.Skip(err)
	}
	private := join(t.TempDir(), "private.txt")
	if err := os.WriteFile(private, []byte("sensitive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(private, join(snap, "test.txt")); err != nil {
		t.Fatal(err)
	}
	m := M{"dataset_name": fixtureDataset, "local_path": base, "prefer_local_cache": true, "train_split": "train"}
	got := datasetCall(t, s, "POST", "check-format", m, 200)
	if obj(list(got["preview_samples"])[0])["text"] != "ok" {
		t.Fatal(got)
	}
	m["train_split"] = "test"
	datasetCall(t, s, "POST", "check-format", m, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": base}, 200)
	if _, err := os.Stat(private); err != nil {
		t.Fatal("deleted external file", err)
	}
}

type datasetTransport func(*http.Request) (*http.Response, error)

func (d datasetTransport) RoundTrip(r *http.Request) (*http.Response, error) { return d(r) }

func TestDatasetModelScope(t *testing.T) {
	s := datasetService(t)
	if err := s.set("hub_source", "modelscope"); err != nil {
		t.Fatal(err)
	}
	contents := `[{"question":"问","answer":"答"}]`
	transport := datasetTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-HF-Token") != "" {
			t.Errorf("HF token leaked: %v", r.Header)
		}
		rec := httptest.NewRecorder()
		switch r.URL.Path {
		case "/datasets/" + fixtureDataset + ".git/info/refs":
			fmt.Fprint(rec, "001e# service=git-upload-pack\n00000038"+fixtureDatasetRev+" HEAD\x00side-band\n0000")
		case "/api/v1/datasets/" + fixtureDataset + "/repo/tree":
			if r.URL.Query().Get("Revision") != fixtureDatasetRev {
				t.Error("revision missing")
			}
			respond(rec, 200, M{"Data": M{"Files": []M{{"Path": "test.json", "Size": len(contents), "Sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(contents))), "IsLFS": true}}}})
		case "/datasets/" + fixtureDataset + "/resolve/" + fixtureDatasetRev + "/test.json":
			io.WriteString(rec, contents)
		default:
			t.Errorf("unexpected scope request %s", r.URL)
			http.NotFound(rec, r)
		}
		return rec.Result(), nil
	})
	msOriginal, filesOriginal := msClient.Transport, msFilesClient.Transport
	msClient.Transport, msFilesClient.Transport = transport, transport
	defer func() { msClient.Transport, msFilesClient.Transport = msOriginal, filesOriginal }()
	info := datasetCall(t, s, "POST", "check-format", M{"dataset_name": fixtureDataset, "train_split": "test"}, 200)
	if num(info, "total_rows") != 1 {
		t.Fatal(info)
	}
	r := httptest.NewRequest("POST", "/api/hub/datasets/download", strings.NewReader(encode(M{"repo_id": fixtureDataset})))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-HF-Token", "no-forward")
	datasetRequest(t, s, r, 202)
	datasetFinished(t, s, fixtureDataset, "complete")
}

func TestDatasetParquetRanges(t *testing.T) {
	s := datasetService(t)
	type sample struct {
		Text string `parquet:"text"`
	}
	var data bytes.Buffer
	if err := parquet.Write(&data, []sample{{"你好"}, {"再见"}}); err != nil {
		t.Fatal(err)
	}
	var partial atomic.Bool
	mockDatasetHub(t, s, map[string]string{"train.parquet": data.String()}, func(w http.ResponseWriter, r *http.Request, name string) bool {
		if r.Header.Get("Range") != "" {
			partial.Store(true)
		}
		return false
	})
	h, err := s.openDatasetRepository(httptest.NewRequest("GET", "/", nil), datasetSelection{name: fixtureDataset})
	if err != nil {
		t.Fatal(err)
	}
	defer h.close()
	d := newDatasetRows(1, true)
	reader := &datasetRange{ctx: t.Context(), hub: h, member: h.snapshot.Siblings[0]}
	if err = d.readParquet(t.Context(), reader, int64(data.Len())); err != nil {
		t.Fatal(err)
	}
	if len(d.rows) != 1 || d.rows[0]["text"] != "你好" || d.total != 2 || !partial.Load() {
		t.Fatal(d.rows, d.total, partial.Load())
	}
}

func TestDatasetPinnedPreview(t *testing.T) {
	s := datasetService(t)
	mockDatasetHub(t, s, map[string]string{"train.json": `[{"text":"new"}]`}, nil)
	oldRev := "deadbeef"
	snap := join(s.cache(), datasetFolder(fixtureDataset), "snapshots", oldRev)
	if err := os.MkdirAll(snap, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(snap, "train.json"), []byte(`[{"text":"old"}]`), 0600); err != nil {
		t.Fatal(err)
	}
	preview := datasetCall(t, s, "POST", "check-format", M{"dataset_name": fixtureDataset}, 200)
	path := str(preview, "resolved_path")
	if !strings.Contains(path, "revision="+fixtureDatasetRev) || !strings.Contains(path, "source=huggingface") {
		t.Fatal(path)
	}
	rows, _, err := s.datasetSeed(t.Context(), path, "", "", 1)
	if err != nil || len(rows) != 1 || rows[0]["text"] != "new" {
		t.Fatal(rows, err)
	}
	rows, _, key, err := s.inspectDatasetSeed(t.Context(), fixtureDataset, "", "train", 1)
	if err != nil || len(rows) != 1 || rows[0]["text"] != "old" || !strings.Contains(key, "cache=") {
		t.Fatal(rows, key, err)
	}
	for _, bad := range []string{
		strings.Replace(path, fixtureDatasetRev, "abcdef1234567", 1),
		strings.Replace(path, "source=huggingface", "source=modelscope", 1),
		strings.Replace(path, fixtureDatasetRev, "not-a-revision", 1),
		strings.Replace(path, "source=huggingface", "source=invalid", 1),
		path + "&cache=",
	} {
		if _, _, err := s.datasetSeed(t.Context(), bad, "", "", 1); err == nil {
			t.Error("seed mismatch accepted", bad)
		}
	}
}

func TestDatasetManifestValidation(t *testing.T) {
	o := modelOrigin{dataset: true}
	part := file{Name: "tokens-00000-of-00001.bin", Size: 128, BlobID: fixtureDatasetRev}
	x := manifest{SHA: fixtureDatasetRev, Siblings: []file{part}}
	if plan, err := o.plan(x, "", "", nil); err != nil || len(plan) != 1 {
		t.Fatal("dataset shards must not be parsed as model weights", err)
	}
	x.Siblings = append(x.Siblings, part)
	if _, err := o.plan(x, "", "", nil); err == nil {
		t.Fatal("duplicate manifest entry")
	}
}

func TestDatasetHubRecipeRoundTrip(t *testing.T) {
	s := datasetService(t)
	calls := mockDatasetHub(t, s, map[string]string{
		".huggingface.yaml": "configs:\n- config_name: zh\n  data_files:\n  - split: exam\n    path: data/held-out.jsonl\n",
		"data/held-out.jsonl": `{"question":"一加一","answer":"二","messages":[{"role":"user","content":"一加一"}]}
{"question":"一加二","answer":"三","messages":[{"role":"user","content":"一加二"}]}`,
	}, nil)
	datasetCall(t, s, "POST", "download", M{"repo_id": fixtureDataset}, 202)
	datasetFinished(t, s, fixtureDataset, "complete")
	before := calls.Load()
	info := recipeRequest(t, s, "POST", "seed/inspect", M{"dataset_name": fixtureDataset, "subset": "zh", "split": "exam", "preview_size": 1}, 200)
	if samples := list(info["preview_rows"]); len(samples) != 1 || obj(samples[0])["answer"] != "二" ||
		!strings.Contains(str(info, "resolved_path"), "cache=") {
		t.Fatal(info)
	}
	cfg := M{
		"seed_config": M{"source": M{"seed_type": "hf", "path": info["resolved_path"]}, "sampling_strategy": "ordered"},
		"columns":     []M{{"column_type": "expression", "name": "question_answer", "expr": "{{ question }}={{ answer }}"}},
	}
	job := recipeStart(t, s, cfg, M{"execution_type": "full", "rows": 3, "run_name": "离线往返", "run_config": M{"buffer_size": 2}})
	finished := recipeWait(t, s, job, "completed")
	items := list(datasetCall(t, s, "GET", "local", nil, 200)["datasets"])
	if len(items) != 1 {
		t.Fatal(items)
	}
	row := obj(items[0])
	if row["source"] != "recipe" || row["label"] != "离线往返" || num(row, "rows") != 3 ||
		num(obj(row["metadata"]), "num_completed_batches") != 2 || row["path"] != join(str(finished, "artifact_path"), "parquet-files") {
		t.Fatal(row, finished)
	}
	preview := datasetCall(t, s, "POST", "check-format", M{"dataset_name": row["path"]}, 200)
	values := list(preview["preview_samples"])
	if len(values) != 3 || obj(values[0])["question_answer"] != "一加一=二" || obj(values[1])["question_answer"] != "一加二=三" ||
		obj(values[2])["question_answer"] != "一加一=二" || preview["detected_format"] != "chatml" {
		t.Fatal(preview)
	}
	reused, _, err := s.datasetSeed(t.Context(), str(row, "path")+"/*.parquet", "", "", 2)
	if err != nil || len(reused) != 2 || obj(list(reused[1]["messages"])[0])["content"] != "一加二" {
		t.Fatal(reused, err)
	}
	if calls.Load() != before {
		t.Fatal("using cached seed or published result contacted Hub")
	}
}

func TestDatasetSplitInference(t *testing.T) {
	s := datasetService(t)
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	if _, err := gz.Write([]byte(`{"text":"压缩记录"}`)); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	calls := mockDatasetHub(t, s, map[string]string{
		"data/exam-00000-of-00001.jsonl.gz": data.String(),
		"train1.jsonl":                      `{"text":"训练"}`,
		"data/dev.json":                     `[{"text":"验证"}]`,
		"eval.csv":                          "text\n测试\n",
		"__MACOSX/a.json":                   "ignored",
		"LICENSE.txt":                       "ignored",
		"config.json":                       "ignored",
	}, nil)
	m := M{"dataset_name": fixtureDataset}
	splits := list(datasetCall(t, s, "POST", "hub-options", m, 200)["splits"])
	var names []string
	for _, row := range splits {
		names = append(names, str(obj(row), "split"))
	}
	if !slices.Equal(names, []string{"train", "validation", "test", "exam"}) {
		t.Fatal(splits)
	}
	for split, expected := range map[string]string{"train": "训练", "val": "验证", "test": "测试", "exam": "压缩记录"} {
		m["split"] = split
		out := datasetCall(t, s, "POST", "check-format", m, 200)
		if obj(list(out["preview_samples"])[0])["text"] != expected {
			t.Fatal(split, out)
		}
	}
	offline := calls.Load()
	m["local_path"] = join(t.TempDir(), "not-a-cache")
	if missing := datasetCall(t, s, "POST", "local-options", m, 200); missing["cache_available"] != false || calls.Load() != offline {
		t.Fatal("missing local option contacted the network", missing)
	}
}

func TestDatasetMissingPayload(t *testing.T) {
	s := datasetService(t)
	base := join(s.cache(), datasetFolder(fixtureDataset))
	empty := join(base, "snapshots", fixtureDatasetRev)
	if err := os.MkdirAll(empty, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(join(empty, "README.md"), []byte("metadata only"), 0600); err != nil {
		t.Fatal(err)
	}
	if rows := list(datasetCall(t, s, "GET", "cached", nil, 200)["cached"]); len(rows) != 0 {
		t.Fatal(rows)
	}
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": base}, 400)
	if _, err := os.Stat(empty); err != nil {
		t.Fatal("unlisted metadata directory removed", err)
	}
}
