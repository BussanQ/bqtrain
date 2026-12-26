package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

func (d *datasetRows) readColumnar(ctx context.Context, src io.ReaderAt, size int64, name string) error {
	if strings.EqualFold(filepath.Ext(name), ".parquet") {
		return d.readParquet(ctx, src, size)
	}
	return d.readArrow(ctx, src, size)
}

// HF datasets writes IPC streams. Standalone .arrow exports can instead be
// IPC files. Both readers lend out a batch only until the next Read.
func (d *datasetRows) readArrow(ctx context.Context, source io.ReaderAt, size int64) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("Arrow 文件内容或模式无效")
		}
	}()
	var magic [6]byte
	if _, err = source.ReadAt(magic[:], 0); err != nil {
		return err
	}
	section := io.NewSectionReader(source, 0, size)
	options := []ipc.Option{ipc.WithMetadataSizeLimit(16 << 20), ipc.WithBodySizeLimit(datasetMaxBatch)}
	var read func() (arrow.RecordBatch, error)
	if bytes.Equal(magic[:], ipc.Magic) {
		r, err := ipc.NewFileReader(section, options...)
		if err != nil {
			return fmt.Errorf("无法打开 Arrow 文件：%w", err)
		}
		defer r.Close()
		read = r.Read
	} else {
		r, err := ipc.NewReader(section, options...)
		if err != nil {
			return fmt.Errorf("无法打开 Arrow 数据流：%w", err)
		}
		defer r.Release()
		read = r.Read
	}
	for {
		if err = ctx.Err(); err != nil {
			return err
		}
		if d.full() && (!d.preview || size > datasetCountBytes) {
			d.unknown = true
			return nil
		}
		batch, err := read()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("无法解析 Arrow 数据：%w", err)
		}
		if batch.NumRows() < 0 || batch.NumRows() > 1<<52-d.total || batch.NumCols() > datasetMaxColumns {
			return errors.New("Arrow 行数或列数无效")
		}
		fields := batch.Schema().Fields()
		for _, field := range fields {
			if err = d.addColumns([]string{field.Name}); err != nil {
				return err
			}
		}
		d.total += batch.NumRows()
		for i := 0; i < int(batch.NumRows()) && !d.full(); i++ {
			if err = ctx.Err(); err != nil {
				return err
			}
			row := M{}
			left := datasetMaxRecord
			for j, field := range fields {
				value, err := datasetArrowCell(batch.Column(j), i, &left)
				if err != nil {
					return err
				}
				row[field.Name] = datasetValue(value, d.preview)
			}
			if err = d.keep(row); err != nil {
				return err
			}
		}
	}
}

// Retrieve lists and structs without flattening chat messages or encoding
// binary image/audio columns as strings. Copy data backed by the IPC buffer.
func datasetArrowCell(column arrow.Array, i int, left *int) (any, error) {
	*left -= 16
	if *left < 0 {
		return nil, errors.New("单行 Arrow 数据过大")
	}
	if column.IsNull(i) {
		return nil, nil
	}
	switch v := column.(type) {
	case *array.Dictionary:
		return datasetArrowCell(v.Dictionary(), v.GetValueIndex(i), left)
	case *array.Struct:
		fields := v.DataType().(*arrow.StructType).Fields()
		item := M{}
		for j, field := range fields {
			value, err := datasetArrowCell(v.Field(j), i, left)
			if err != nil {
				return nil, err
			}
			item[field.Name] = value
		}
		return item, nil
	case array.ListLike:
		start, end := v.ValueOffsets(i)
		child := v.ListValues()
		if start < 0 || end < start || end > int64(child.Len()) || end-start > int64(*left/16) {
			return nil, errors.New("Arrow 列表越界或过大")
		}
		items := make([]any, end-start)
		for n := range items {
			value, err := datasetArrowCell(child, int(start)+n, left)
			if err != nil {
				return nil, err
			}
			items[n] = value
		}
		return items, nil
	}
	switch value := column.GetOneForMarshal(i).(type) {
	case string:
		*left -= len(value)
		if *left >= 0 {
			return strings.Clone(value), nil
		}
	case []byte:
		*left -= len(value)
		if *left >= 0 {
			return bytes.Clone(value), nil
		}
	default:
		return value, nil
	}
	return nil, errors.New("单行 Arrow 数据过大")
}
