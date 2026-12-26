package native

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"bqtrain/internal/recipe"
)

type recipeSpool struct {
	table  recipe.Table
	dir    *os.Root
	file   *os.File
	writer *bufio.Writer
	index  []byte
	size   uint64
}

// Each entry is the byte offset of row N*256, starting at row 256.
// Even a ten-million-row output needs less than 320 KiB per table.
const recipeIndexStride = 256

type recipeOutput struct {
	recipeSpool
	job            *recipeJob
	svc            *Service
	identity       string
	parent         *os.Root
	pending, final string
	processors     map[string]*recipeSpool
}

func (s *Service) createRecipeOutput(job *recipeJob) (*recipeOutput, error) {
	out := &recipeOutput{job: job, svc: s, processors: map[string]*recipeSpool{}}
	if job.mode == "preview" {
		return out, nil
	}
	dir, err := s.datasetDir("recipes", true)
	if err != nil {
		return nil, err
	}
	out.parent = dir
	out.pending = ".pending-" + job.id
	out.final = "recipe_bq_" + job.id
	if err = dir.Mkdir(out.pending, 0700); err != nil {
		dir.Close()
		return nil, err
	}
	if err = out.open(dir, out.pending); err != nil {
		_ = dir.Remove(out.pending)
		dir.Close()
		return nil, err
	}
	out.identity, err = rootIdentity(out.dir)
	if err == nil {
		_, err = s.db.Exec("INSERT INTO bq_recipe_staging(id,identity) VALUES(?,?)", job.id, out.identity)
	}
	if err != nil {
		out.close()
		return nil, err
	}
	return out, nil
}

func (sp *recipeSpool) open(parent *os.Root, name string) error {
	dir, e := openWorkspaceDir(parent, name)
	if e != nil {
		return e
	}
	f, e := dir.OpenFile("data.jsonl", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if e != nil {
		dir.Close()
		return e
	}
	sp.dir = dir
	sp.file = f
	sp.writer = bufio.NewWriterSize(f, 128<<10)
	return nil
}
func (sp *recipeSpool) close() {
	if sp.file != nil {
		sp.file.Close()
	}
	if sp.dir != nil {
		sp.dir.Close()
	}
}
func (out *recipeOutput) close() {
	for _, p := range out.processors {
		p.close()
	}
	out.recipeSpool.close()
	if out.parent != nil {
		if out.pending != "" && recipeDirMatches(out.parent, out.pending, out.identity) {
			if err := out.parent.RemoveAll(out.pending); err == nil {
				out.svc.forgetRecipeOutput(out.job.id)
			}
		}
		out.parent.Close()
	}
}
func (sp *recipeSpool) append(row M) (json.RawMessage, error) {
	raw, e := sp.table.Add(row)
	if e != nil {
		return nil, e
	}
	if sp.writer != nil {
		if sp.table.Count > 1 && (sp.table.Count-1)%recipeIndexStride == 0 {
			sp.index = binary.LittleEndian.AppendUint64(sp.index, sp.size)
		}
		if _, e = sp.writer.Write(raw); e != nil {
			return nil, e
		}
		if e = sp.writer.WriteByte('\n'); e != nil {
			return nil, e
		}
		sp.size += uint64(len(raw)) + 1
	}
	return raw, nil
}

func (out *recipeOutput) add(result recipe.Output) error {
	raw, e := out.append(result.Row)
	if e != nil {
		return e
	}
	j := out.job
	encoded := map[string]json.RawMessage{}
	total := len(raw)
	for name, row := range result.Artifacts {
		sub := out.processors[name]
		if sub == nil {
			sub = &recipeSpool{}
			if out.parent != nil {
				rel := join("processors-outputs", name)
				if e = cacheDir(out.dir, rel); e != nil {
					return e
				}
				if e = sub.open(out.dir, rel); e != nil {
					return e
				}
			}
			out.processors[name] = sub
		}
		value, err := sub.append(row)
		if err != nil {
			return err
		}
		total += len(value)
		encoded[name] = value
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.mode == "preview" {
		if j.sampleBytes+total > 128<<20 {
			return errors.New("预览数据超过 128 MiB，请减少行数或使用完整生成")
		}
	} else if len(j.samples) >= 500 || j.sampleBytes+total > 8<<20 {
		return nil
	}
	j.samples = append(j.samples, raw)
	j.sampleBytes += total
	if len(encoded) > 0 {
		if j.transformed == nil {
			j.transformed = map[string][]json.RawMessage{}
		}
		for name, value := range encoded {
			j.transformed[name] = append(j.transformed[name], value)
		}
	}
	return nil
}
func (sp *recipeSpool) flush(ctx context.Context, shard int) error {
	if err := sp.writer.Flush(); err != nil {
		return err
	}
	if err := sp.file.Sync(); err != nil {
		return err
	}
	if len(sp.index) > 0 {
		if _, err := writeWorkspaceFile(sp.dir, "data.idx", bytes.NewReader(sp.index), 1<<20, ""); err != nil {
			return err
		}
	}
	if _, err := sp.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := sp.dir.Mkdir("parquet-files", 0700); err != nil {
		return err
	}
	dir, err := sp.dir.OpenRoot("parquet-files")
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = sp.table.WriteParquet(ctx, dir, sp.file, shard); err != nil {
		return err
	}
	if err = sp.file.Close(); err != nil {
		return err
	}
	sp.file = nil
	return nil
}

// The dataset library only sees an artifact after every shard, processor and
// metadata file was successfully written. Cancelled staging trees are private.
func (out *recipeOutput) publish(ctx context.Context, analysis M, merge bool) error {
	j := out.job
	shard := j.batchSize
	if merge {
		shard = out.table.Count
	}
	if e := out.flush(ctx, shard); e != nil {
		return e
	}
	for _, sub := range out.processors {
		if e := sub.flush(ctx, shard); e != nil {
			return e
		}
	}
	meta := maps.Clone(analysis)
	count := (out.table.Count + shard - 1) / shard
	meta["actual_num_records"] = out.table.Count
	meta["total_num_batches"], meta["num_completed_batches"] = count, count
	meta["name"], meta["job_id"], meta["created_at"] = j.name, j.id, j.started
	meta["processors"] = slices.Sorted(maps.Keys(out.processors))
	if _, e := writeWorkspaceFile(out.dir, "metadata.json", strings.NewReader(encode(meta)), 2<<20, ""); e != nil {
		return e
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if ctx.Err() != nil || j.status == "cancelling" {
		return context.Canceled
	}
	if !recipeDirMatches(out.parent, out.pending, out.identity) {
		return errors.New("临时数据目录已被移动或替换")
	}
	if _, err := out.parent.Lstat(out.final); !errors.Is(err, os.ErrNotExist) {
		return errors.New("数据集目录已存在或不可用")
	}
	if e := out.parent.Rename(out.pending, out.final); e != nil {
		return e
	}
	out.pending = ""
	j.artifact = join(out.parent.Name(), out.final)
	j.samples = nil
	j.transformed = nil
	j.sampleBytes = 0
	return nil
}

func (s *Service) recipeDirectory(path string) (*os.Root, error) {
	name := filepath.Base(path)
	if !workspaceBaseName(name) || !strings.HasPrefix(name, "recipe_") || path != join(s.recipeDatasetsDir(), name) {
		return nil, badSeed
	}
	return s.datasetDir(join("recipes", name), false)
}

// Indexes are optional. A missing or truncated sidecar falls back to the
// JSONL stream and is never used to read a different file.
func recipeSeek(dir *os.Root, f *os.File, processor string, offset int) int {
	block := offset / recipeIndexStride
	if block == 0 {
		return offset
	}
	idx, err := openWorkspaceFile(dir, recipeDataPath(processor, "data.idx"))
	if err != nil {
		return offset
	}
	defer idx.Close()
	var buf [8]byte
	if _, err = idx.ReadAt(buf[:], int64(block-1)*8); err != nil {
		return offset
	}
	pos := int64(binary.LittleEndian.Uint64(buf[:]))
	if pos <= 0 {
		return offset
	}
	if _, err = f.ReadAt(buf[:2], pos-1); err != nil || buf[0] != '\n' || buf[1] != '{' {
		return offset
	}
	if _, err = f.Seek(pos, io.SeekStart); err != nil {
		return offset
	}
	return offset % recipeIndexStride
}

func recipePage(ctx context.Context, dir *os.Root, processor string, offset, limit int) ([]json.RawMessage, error) {
	f, e := openWorkspaceFile(dir, recipeDataPath(processor, "data.jsonl"))
	if e != nil {
		return nil, e
	}
	defer f.Close()
	offset = recipeSeek(dir, f, processor, offset)
	scan := bufio.NewScanner(f)
	scan.Buffer(make([]byte, 64<<10), 32<<20+1)
	values := []json.RawMessage{}
	size := 0
	for scan.Scan() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if offset > 0 {
			offset--
			continue
		}
		size += len(scan.Bytes())
		if size > 128<<20 {
			return nil, fmt.Errorf("此页数据过大，请减少单页行数")
		}
		if !json.Valid(scan.Bytes()) {
			return nil, errors.New("数据集已损坏")
		}
		values = append(values, slices.Clone(scan.Bytes()))
		if len(values) == limit {
			break
		}
	}
	return values, scan.Err()
}
