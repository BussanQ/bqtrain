package recipe

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/parquet-go/parquet-go"
	"github.com/parquet-go/parquet-go/compress/snappy"
)

// Infer one schema for all shards. Rows are spooled as JSONL while running,
// then streamed into Parquet without loading a full production job into RAM.
type Table struct {
	Count    int
	shape    field
	nodes    int
	distinct int
	hash     maphash.Seed
}
type field struct {
	kind    string
	fields  map[string]*field
	element *field
	count   int
	seen    map[uint64]struct{}
	capped  bool
}

func (t *Table) Add(row Map) (json.RawMessage, error) {
	raw, err := json.Marshal(row)
	if err != nil {
		return nil, err
	}
	if len(raw) > 32<<20 {
		return nil, errors.New("单行数据超过 32 MiB")
	}
	if t.Count == 0 {
		t.hash = maphash.MakeSeed()
	}
	normal, err := decodeRow(raw)
	if err != nil {
		return nil, err
	}
	if err = t.observe(&t.shape, normal, 0); err != nil {
		return nil, err
	}
	t.Count++
	return raw, nil
}
func decodeRow(raw []byte) (Map, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var row Map
	err := dec.Decode(&row)
	return row, err
}
func (t *Table) observe(f *field, v any, depth int) error {
	if v == nil {
		return nil
	}
	if depth > 24 || t.nodes > 2048 {
		return errors.New("数据结构过深或字段过多")
	}
	f.count++
	if depth == 1 && !f.capped {
		if f.seen == nil {
			f.seen = map[uint64]struct{}{}
		}
		raw, _ := json.Marshal(v)
		key := maphash.Bytes(t.hash, raw)
		if _, seen := f.seen[key]; !seen {
			if t.distinct >= 500000 {
				f.capped = true
				f.seen = nil
			} else {
				f.seen[key] = struct{}{}
				t.distinct++
			}
		}
	}
	kind := "string"
	switch x := v.(type) {
	case Map:
		kind = "struct"
		if f.fields == nil {
			f.fields = map[string]*field{}
		}
		for k, cell := range x {
			if strings.TrimSpace(k) == "" || len(k) > 4096 || strings.ContainsRune(k, 0) {
				return errors.New("数据字段名称无效")
			}
			sub := f.fields[k]
			if sub == nil {
				t.nodes++
				sub = &field{}
				f.fields[k] = sub
			}
			if err := t.observe(sub, cell, depth+1); err != nil {
				return fmt.Errorf("%s：%w", k, err)
			}
		}
	case []any:
		kind = "list"
		if f.element == nil {
			t.nodes++
			f.element = &field{}
		}
		for _, cell := range x {
			if err := t.observe(f.element, cell, depth+1); err != nil {
				return err
			}
		}
	case bool:
		kind = "bool"
	case json.Number:
		if _, err := x.Int64(); err == nil {
			kind = "int64"
		} else if _, err := x.Float64(); err == nil {
			kind = "float64"
		} else {
			return errors.New("数字超出范围")
		}
	}
	if f.kind == "" {
		f.kind = kind
	}
	if f.kind != kind {
		if (kind == "int64" || kind == "float64") && (f.kind == "int64" || f.kind == "float64") {
			f.kind = "float64"
		} else {
			// Mixed-type category options are valid JSON. Retain their JSON values in
			// JSONL and use a UTF-8 representation in this Parquet column.
			f.kind = "mixed"
		}
	}
	return nil
}

func (t *Table) Summary(target int) Map {
	stats := []Map{}
	names := slices.Sorted(maps.Keys(t.shape.fields))
	for _, name := range names {
		f := t.shape.fields[name]
		label := f.kind
		if label == "" {
			label = "null"
		}
		row := Map{"column_name": name, "simple_dtype": label, "num_records": t.Count, "num_null": t.Count - f.count}
		if !f.capped {
			row["num_unique"] = len(f.seen)
		}
		stats = append(stats, row)
	}
	return Map{"columns": names, "column_statistics": stats, "num_records": t.Count, "target_num_records": target}
}

func (f *field) node() parquet.Node {
	switch f.kind {
	case "struct":
		if len(f.fields) > 0 {
			g := parquet.Group{}
			for k, child := range f.fields {
				g[k] = parquet.Optional(child.node())
			}
			return g
		}
	case "list":
		return parquet.List(parquet.Optional(f.element.node()))
	case "bool":
		return parquet.Leaf(parquet.BooleanType)
	case "int64":
		return parquet.Int(64)
	case "float64":
		return parquet.Leaf(parquet.DoubleType)
	}
	return parquet.String()
}

// Optional primitive values require pointers. Non-pointer zero values are
// interpreted as nulls by the dynamic map writer (including false and "").
func (f *field) parquetValue(v any) any {
	if v == nil {
		return nil
	}
	switch f.kind {
	case "struct":
		if len(f.fields) > 0 {
			m := object(v)
			for key, child := range f.fields {
				m[key] = child.parquetValue(m[key])
			}
			return m
		}
	case "list":
		a := array(v)
		for i, cell := range a {
			a[i] = f.element.parquetValue(cell)
		}
		return a
	case "bool":
		return new(v.(bool))
	case "int64":
		n, _ := v.(json.Number).Int64()
		return &n
	case "float64":
		n, _ := v.(json.Number).Float64()
		return &n
	}
	if s, ok := v.(string); ok {
		return &s
	}
	raw, _ := json.Marshal(v)
	return new(string(raw))
}

func (t *Table) WriteParquet(ctx context.Context, dir *os.Root, input io.Reader, shardRows int) (err error) {
	if t.Count == 0 || len(t.shape.fields) == 0 {
		return errors.New("没有可导出的数据")
	}
	defer func() {
		if recover() != nil {
			err = errors.New("无法将此列结构保存为 Parquet，请检查嵌套类型")
		}
	}()
	schema := parquet.NewSchema("dataset", t.shape.node())
	if shardRows <= 0 {
		shardRows = t.Count
	}
	reader := bufio.NewReader(input)
	for start := 0; start < t.Count; start += shardRows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		name := fmt.Sprintf("train-%06d.parquet", start/shardRows)
		err := t.writePart(ctx, dir, name, schema, reader, min(t.Count-start, shardRows))
		if err != nil {
			return err
		}
	}
	return nil
}

func (t *Table) writePart(ctx context.Context, dir *os.Root, name string, schema *parquet.Schema, reader *bufio.Reader, count int) error {
	file, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	w := parquet.NewGenericWriter[any](file, schema, parquet.Compression(&snappy.Codec{}), parquet.MaxRowsPerRowGroup(4096))
	var slot [1]any
	for range count {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			return err
		}
		row, err := decodeRow(line)
		if err != nil {
			return err
		}
		slot[0] = t.shape.parquetValue(row)
		if _, err = w.Write(slot[:]); err != nil {
			return err
		}
	}
	if err = w.Close(); err != nil {
		return err
	}
	return file.Sync()
}
