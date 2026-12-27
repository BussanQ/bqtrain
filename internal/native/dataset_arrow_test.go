package native

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func fixtureArrow(t *testing.T, stream bool) []byte {
	t.Helper()
	text := arrow.BinaryTypes.String
	msg := arrow.StructOf(arrow.Field{Name: "role", Type: text}, arrow.Field{Name: "content", Type: text})
	schema := arrow.NewSchema([]arrow.Field{{Name: "messages", Type: arrow.ListOf(msg)}, {Name: "ok", Type: arrow.FixedWidthTypes.Boolean}}, nil)
	data := `[{"messages":[{"role":"user","content":"你好"},{"role":"assistant","content":"回复"}],"ok":true}]`
	batch, _, err := array.RecordFromJSON(memory.DefaultAllocator, schema, strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer batch.Release()
	var out bytes.Buffer
	var writer interface {
		Write(arrow.RecordBatch) error
		Close() error
	}
	if stream {
		writer = ipc.NewWriter(&out, ipc.WithSchema(schema))
	} else {
		writer, err = ipc.NewFileWriter(&out, ipc.WithSchema(schema), ipc.WithZstd())
		if err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err = writer.Write(batch); err != nil {
			t.Fatal(err)
		}
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestDatasetArrow(t *testing.T) {
	s := datasetService(t)
	for _, stream := range []bool{true, false} {
		data := fixtureArrow(t, stream)
		path := datasetPost(t, s, "测试.arrow", data, nil, 200)
		got := datasetCall(t, s, "POST", "check-format", M{"dataset_name": path}, 200)
		if got["detected_format"] != "chatml" || num(got, "total_rows") != 2 {
			t.Fatal(got)
		}
		rows, cols, err := s.datasetSeed(t.Context(), path, "", "", 1)
		if err != nil || len(rows) != 1 || len(cols) != 2 || rows[0]["ok"] != true ||
			obj(list(rows[0]["messages"])[1])["content"] != "回复" {
			t.Fatal(rows, cols, err)
		}
		datasetPost(t, s, "invalid.arrow", data[:16], nil, 400)
	}
}

func putArrowFixture(t *testing.T, root string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{
		"dataset_info.json":               []byte(`{"config_name":"zh","splits":{"train":{"num_examples":4},"test":{"num_examples":2}}}`),
		"demo-train-00000-of-00002.arrow": data,
		"demo-train-00001-of-00002.arrow": data,
		"demo-test.arrow":                 data,
		"cache-abcd.arrow":                []byte("not a source shard"),
	} {
		if err := os.WriteFile(join(root, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDatasetProcessedCaches(t *testing.T) {
	s := datasetService(t)
	base := t.TempDir()
	t.Setenv("HF_DATASETS_CACHE", base)
	cache := join(base, "demo___qa")
	data := fixtureArrow(t, true)
	dir := join(cache, "zh", "0.0.0", fixtureDatasetRev)
	putArrowFixture(t, dir, data)
	key := func(name string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(name)))[:32] }
	app := join(s.root, "workspace", "cache", "hf-datasets", "snapshot-loads", key(s.cache()), key(fixtureDataset), fixtureDatasetRev)
	putArrowFixture(t, join(app, "data", "qa", "zh", "0.0.0", "abc1234"), data)
	m := M{"version": 1, "complete": true, "repo_id": fixtureDataset, "hub_cache": s.cache(), "commit_hash": fixtureDatasetRev}
	if err := os.WriteFile(join(app, "metadata.json"), []byte(encode(m)), 0600); err != nil {
		t.Fatal(err)
	}
	stale := join(base, "other___test", "default", "0.0.0", "bad.incomplete")
	putArrowFixture(t, stale, data)
	ignored := join(base, "ignore___this")
	if err := os.Symlink(cache, ignored); err != nil {
		t.Skip(err)
	}
	inventory := list(datasetCall(t, s, "GET", "cached", nil, 200)["cached"])
	if len(inventory) != 2 {
		t.Fatal(inventory)
	}
	for _, entry := range inventory {
		row := obj(entry)
		if row["repo_id"] != fixtureDataset || row["processed_cache"] != true || num(row, "size_bytes") != 3*len(data) {
			t.Fatal(row)
		}
		load := str(row, "load_cache_path")
		if load != cache && load != join(app, "data") {
			t.Fatal(load)
		}
		sel := M{"dataset_name": fixtureDataset, "local_path": load, "subset": "zh", "train_split": "train", "prefer_local_cache": true}
		if options := list(datasetCall(t, s, "POST", "local-options", sel, 200)["splits"]); len(options) != 2 || obj(options[0])["split"] != "train" {
			t.Fatal(options)
		}
		preview := datasetCall(t, s, "POST", "check-format", sel, 200)
		if num(preview, "total_rows") != 4 || preview["detected_format"] != "chatml" {
			t.Fatal(preview)
		}
		seed := str(preview, "resolved_path")
		if !strings.Contains(seed, "revision="+fixtureDatasetRev) {
			t.Fatal(seed)
		}
		rows, _, err := s.datasetSeed(t.Context(), seed, "", "", 0)
		if err != nil || len(rows) != 4 {
			t.Fatal(rows, err)
		}
		sel["train_split"] = "test"
		if test := datasetCall(t, s, "POST", "check-format", sel, 200); num(test, "total_rows") != 2 {
			t.Fatal(test)
		}
	}
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": "demo/other", "cache_path": cache}, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": "ignore/this", "cache_path": ignored}, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": join(app, "data")}, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": app}, 200)
	if len(list(datasetCall(t, s, "GET", "cached", nil, 200)["cached"])) != 1 {
		t.Fatal("removing a prepared copy also removed another location")
	}
	if err := os.Remove(join(dir, "demo-train-00000-of-00002.arrow")); err != nil {
		t.Fatal(err)
	}
	sel := M{"dataset_name": fixtureDataset, "local_path": cache, "subset": "zh", "train_split": "train"}
	datasetCall(t, s, "POST", "check-format", sel, 400)
	datasetCall(t, s, "DELETE", "cached", M{"repo_id": fixtureDataset, "cache_path": cache}, 200)
}
