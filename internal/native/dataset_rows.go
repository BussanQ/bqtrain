package native

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/parquet-go/parquet-go"
)

// Dataset inspection and recipe seeds use the same decoders. Previews only
// retain ten rows. Large text datasets are streamed without a counting pass.
type datasetRows struct {
	columns []string
	seen    map[string]bool
	rows    []M
	total   int64
	unknown bool
	limit   int
	preview bool
	bytes   int
}

const (
	datasetMaxRecord  = 32 << 20
	datasetMaxBatch   = 128 << 20
	datasetCountBytes = 16 << 20
	datasetMaxColumns = 4096
)

func newDatasetRows(limit int, preview bool) *datasetRows {
	return &datasetRows{seen: make(map[string]bool), rows: []M{}, limit: limit, preview: preview}
}

func (d *datasetRows) full() bool { return d.limit > 0 && len(d.rows) >= d.limit }

func (d *datasetRows) addColumns(names []string) error {
	for _, name := range names {
		if strings.TrimSpace(name) == "" || !utf8.ValidString(name) || len(name) > 4096 {
			return errors.New("数据列名为空、过长或编码无效")
		}
		if !d.seen[name] {
			if len(d.columns) >= datasetMaxColumns {
				return errors.New("数据列数超出上限")
			}
			d.seen[name] = true
			d.columns = append(d.columns, name)
		}
	}
	return nil
}

func (d *datasetRows) keep(row M) error {
	if d.full() {
		return nil
	}
	if len(row) == 0 {
		return errors.New("数据行中没有字段")
	}
	// Count the encoded form, plus a per-row allowance so tiny records cannot
	// consume an unbounded number of Go maps.
	raw, err := json.Marshal(row)
	if err != nil {
		return errors.New("数据包含无法表示的值")
	}
	if len(raw) > datasetMaxRecord {
		return errors.New("单行数据超过 32 MiB")
	}
	d.bytes += len(raw) + 256
	if d.bytes > datasetMaxBatch || len(d.rows) >= 250_000 {
		return errors.New("单次读取的种子数据过多，请缩小采样范围")
	}
	d.rows = append(d.rows, row)
	return nil
}

// Bound allocations even for a malformed file with an unterminated CSV field
// or a single huge JSON object. Reset after each complete row.
type datasetRecordReader struct {
	source io.Reader
	left   int
}

func (r *datasetRecordReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, errors.New("单行数据超过 32 MiB")
	}
	n, err := r.source.Read(p[:min(len(p), r.left)])
	r.left -= n
	return n, err
}

func datasetUTF8(source io.Reader) *bufio.Reader {
	r := bufio.NewReaderSize(source, 64<<10)
	if prefix, _ := r.Peek(3); bytes.Equal(prefix, []byte{0xef, 0xbb, 0xbf}) {
		_, _ = r.Discard(3)
	}
	return r
}

// Top-level key order is significant to the sample table and to recipe forms.
func datasetObject(dec *json.Decoder) (M, []string, error) {
	first, err := dec.Token()
	if err != nil {
		return nil, nil, err
	}
	if first != json.Delim('{') {
		return nil, nil, errors.New("JSON 的每条记录必须是对象")
	}
	row := M{}
	keys := []string{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		key, ok := token.(string)
		_, duplicate := row[key]
		if !ok || duplicate || len(keys) >= datasetMaxColumns {
			return nil, nil, errors.New("JSON 列名重复或列数超出上限")
		}
		var value any
		if err = dec.Decode(&value); err != nil {
			return nil, nil, err
		}
		row[key] = value
		keys = append(keys, key)
	}
	_, err = dec.Token()
	return row, keys, err
}

func (d *datasetRows) readJSON(ctx context.Context, r *datasetRecordReader, count bool) error {
	stream := bufio.NewReader(r)
	var first byte
	for {
		b, err := stream.ReadByte()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if b != ' ' && b != '\n' && b != '\t' && b != '\r' {
			first = b
			_ = stream.UnreadByte()
			break
		}
	}
	dec := json.NewDecoder(stream)
	dec.UseNumber()
	array := first == '['
	if array {
		if _, err := dec.Token(); err != nil {
			return err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if array && !dec.More() {
			if _, err := dec.Token(); err != nil {
				return err
			}
			if _, err := dec.Token(); err != io.EOF {
				return errors.New("JSON 数组后存在多余内容")
			}
			return nil
		}
		if d.full() && !count {
			d.unknown = true
			return nil
		}
		r.left = datasetMaxRecord
		row, keys, err := datasetObject(dec)
		if err != nil {
			return fmt.Errorf("无法解析第 %d 条 JSON 记录：%w", d.total+1, err)
		}
		if err = d.addColumns(keys); err != nil {
			return err
		}
		if !d.full() {
			for key, value := range row {
				row[key] = datasetValue(value, d.preview)
			}
		}
		d.total++
		if err = d.keep(row); err != nil {
			return err
		}
		if !array && !dec.More() {
			if _, err := dec.Token(); err == io.EOF {
				return nil
			}
			return errors.New("JSON 记录结尾无效")
		}
	}
}

func (d *datasetRows) readCSV(ctx context.Context, r *datasetRecordReader, sep rune, count bool, rewrite *csv.Writer) error {
	if rewrite != nil && sep == ';' {
		// Excel may put a delimiter directive on a separate first line.
		buf := bufio.NewReader(r.source)
		if prefix, _ := buf.Peek(7); len(prefix) >= 6 && strings.EqualFold(string(prefix[:5]), "sep=;") {
			if prefix[5] == '\n' {
				_, _ = buf.Discard(6)
			} else if len(prefix) == 7 && string(prefix[5:]) == "\r\n" {
				_, _ = buf.Discard(7)
			}
		}
		r.source = buf
	}
	dec := csv.NewReader(r)
	dec.Comma = sep
	dec.ReuseRecord = true
	if rewrite != nil {
		dec.FieldsPerRecord = -1
	}
	header, err := dec.Read()
	if err != nil {
		return fmt.Errorf("无法读取 CSV 标题行：%w", err)
	}
	names := append([]string(nil), header...)
	known := map[string]bool{}
	for _, v := range names {
		if known[v] {
			return errors.New("CSV 列名重复")
		}
		known[v] = true
	}
	if err = d.addColumns(names); err != nil {
		return err
	}
	if rewrite != nil {
		if err = rewrite.Write(names); err != nil {
			return err
		}
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.full() && !count && rewrite == nil {
			d.unknown = true
			return nil
		}
		r.left = datasetMaxRecord
		values, err := dec.Read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("无法解析 CSV 数据：%w", err)
		}
		if len(values) > len(names) {
			return errors.New("CSV 数据行的列数超过标题行")
		}
		for _, v := range values {
			if !utf8.ValidString(v) {
				return errors.New("请将 CSV 转为 UTF-8 编码后重试")
			}
		}
		d.total++
		if rewrite != nil {
			for len(values) < len(names) {
				values = append(values, "")
			}
			if err = rewrite.Write(values); err != nil {
				return err
			}
		}
		if d.full() {
			continue
		}
		row := M{}
		for i, v := range values {
			row[names[i]] = v
		}
		if err = d.keep(row); err != nil {
			return err
		}
	}
}

func (d *datasetRows) readText(ctx context.Context, source io.Reader, name string, count bool) error {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == ".gz" || ext == ".gzip" {
		gz, err := gzip.NewReader(source)
		if err != nil {
			return errors.New("无法读取 Gzip 数据")
		}
		defer gz.Close()
		source, count = gz, false
		ext = strings.ToLower(filepath.Ext(name[:len(name)-len(ext)]))
	}
	r := &datasetRecordReader{source: datasetUTF8(source), left: datasetMaxRecord}
	switch ext {
	case ".json", ".jsonl", ".ndjson":
		return d.readJSON(ctx, r, count)
	case ".csv", ".tsv":
		sep := ','
		if ext == ".tsv" {
			sep = '\t'
		}
		return d.readCSV(ctx, r, sep, count, nil)
	case ".txt":
		if err := d.addColumns([]string{"text"}); err != nil {
			return err
		}
		scan := bufio.NewScanner(r)
		scan.Buffer(nil, datasetMaxRecord)
		for scan.Scan() {
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.full() && !count {
				d.unknown = true
				return nil
			}
			r.left = datasetMaxRecord
			d.total++
			if !utf8.Valid(scan.Bytes()) {
				return errors.New("请将文本转为 UTF-8 编码后重试")
			}
			if err := d.keep(M{"text": scan.Text()}); err != nil {
				return err
			}
		}
		return scan.Err()
	}
	return errors.New("不支持此数据格式，请使用 JSON、JSONL、CSV、TSV、TXT、Parquet 或 Arrow")
}

func datasetValue(value any, preview bool) any {
	switch v := value.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if n, err := v.Float64(); err == nil {
			return n
		}
	case []byte:
		if !preview {
			return v
		}
		mime := http.DetectContentType(v)
		if len(v) <= 4<<20 && (mime == "image/png" || mime == "image/jpeg" || mime == "image/webp") {
			return M{"type": "image", "mime": mime, "data": base64.StdEncoding.EncodeToString(v)}
		}
		return fmt.Sprintf("<二进制数据，%d 字节>", len(v))
	case M:
		if b, ok := v["bytes"].([]byte); ok && preview && len(b) > 0 {
			return datasetValue(b, true)
		}
		for k, cell := range v {
			v[k] = datasetValue(cell, preview)
		}
	case []any:
		for i, cell := range v {
			v[i] = datasetValue(cell, preview)
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil
		}
	case float32:
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			return nil
		}
	}
	return value
}

func (d *datasetRows) readParquet(ctx context.Context, source io.ReaderAt, size int64) (err error) {
	return d.parquetRows(ctx, source, size, 0, d.keep)
}

// The offset is relative to this shard. Historical recipe pages can skip
// entire row groups and JSONL exports can consume one row at a time.
func (d *datasetRows) parquetRows(ctx context.Context, source io.ReaderAt, size, offset int64, visit func(M) error) (err error) {
	// A user-supplied schema or encoding can be unsupported by the generic
	// reader. Scope recovery to this decoder, never a whole request or job.
	defer func() {
		if recover() != nil {
			err = errors.New("Parquet 文件内容或模式无效")
		}
	}()
	var trailer [8]byte
	if size < 12 {
		return errors.New("Parquet 文件不完整")
	}
	if _, err = source.ReadAt(trailer[:], size-8); err != nil {
		return err
	}
	footer := int64(binary.LittleEndian.Uint32(trailer[:4]))
	if string(trailer[4:]) != "PAR1" || footer > size-12 || footer > 32<<20 {
		return errors.New("Parquet 文件尾无效或过大")
	}
	pf, err := parquet.OpenFile(source, size, parquet.SkipPageIndex(true), parquet.SkipBloomFilters(true))
	if err != nil {
		return fmt.Errorf("无法读取 Parquet 文件：%w", err)
	}
	for _, field := range pf.Schema().Fields() {
		if err = d.addColumns([]string{field.Name()}); err != nil {
			return err
		}
	}
	count := pf.NumRows()
	if count < 0 || count > 1<<52-d.total {
		return errors.New("Parquet 行数无效")
	}
	d.total += count
	if d.full() || offset >= count {
		return nil
	}
	dec := parquet.NewGenericReader[any](pf)
	defer dec.Close()
	if offset > 0 {
		if err := dec.SeekToRow(offset); err != nil {
			return err
		}
	}
	for !d.full() {
		if err = ctx.Err(); err != nil {
			return err
		}
		var single [1]any
		n, readErr := dec.Read(single[:])
		if n > 0 {
			row, ok := single[0].(M)
			if !ok {
				return errors.New("Parquet 行不是对象")
			}
			for k, v := range row {
				row[k] = datasetValue(v, d.preview)
			}
			if err = visit(row); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("无法解析 Parquet 数据：%w", readErr)
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	return nil
}
