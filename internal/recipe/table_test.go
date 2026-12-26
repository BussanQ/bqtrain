package recipe

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/parquet-go/parquet-go"
)

func TestRecipeParquetRoundtrip(t *testing.T) {
	var table Table
	var spool bytes.Buffer
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	rows := []Map{
		{"truth": false, "num": int64(0), "text": "", "weight": 0.0, "metadata": Map{"zero": int64(0)}, "messages": []any{Map{"role": "user", "content": "你好"}, Map{"role": "assistant", "content": ""}}, "vec": []any{0.0, 0.21}},
		{"truth": true, "num": int64(2), "text": "foo", "weight": 2.5, "metadata": nil, "messages": []any{}, "vec": nil},
		{"truth": nil, "num": nil, "text": nil, "weight": nil, "metadata": nil, "messages": nil, "vec": []any{1.3, nil}},
	}
	for _, row := range rows {
		raw, e := table.Add(row)
		if e != nil {
			t.Fatal(e)
		}
		spool.Write(raw)
		spool.WriteByte('\n')
	}
	if err = table.WriteParquet(t.Context(), dir, &spool, 2); err != nil {
		t.Fatal(err)
	}
	first, err := parquet.ReadFile[any](filepath.Join(dir.Name(), "train-000000.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	last, err := parquet.ReadFile[any](filepath.Join(dir.Name(), "train-000001.parquet"))
	if err != nil {
		t.Fatal(err)
	}
	for i, actual := range append(first, last...) {
		if !reflect.DeepEqual(actual, rows[i]) {
			t.Errorf("row %d\n%#v\n%#v", i, actual, rows[i])
		}
	}
	if len(first) != 2 || len(last) != 1 {
		t.Fatal(first, last)
	}
}
