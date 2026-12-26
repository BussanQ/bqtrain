package native

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type recipeDownload struct {
	id, path, processor, format, name string
	expires                           time.Time
	files                             []string
}

func recipeShards(dir *os.Root, processor string) ([]string, error) {
	if processor != "" && !workspaceBaseName(processor) {
		return nil, badSeed
	}
	rel := recipeDataPath(processor, "parquet-files")
	folder, err := openWorkspaceDir(dir, rel)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	entries, err := fs.ReadDir(folder.FS(), ".")
	if err != nil {
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		name := entry.Name()
		if !datasetFileName(name) || !strings.EqualFold(filepath.Ext(name), ".parquet") {
			continue
		}
		f, err := openWorkspaceFile(folder, name)
		if err != nil {
			return nil, err
		}
		var header [4]byte
		_, err = io.ReadFull(f, header[:])
		f.Close()
		if err != nil || string(header[:]) != "PAR1" {
			return nil, errors.New("生成的 Parquet 分片不完整")
		}
		files = append(files, join(rel, name))
		if len(files) > 10000 {
			return nil, errors.New("分片过多")
		}
	}
	if len(files) == 0 {
		return nil, errors.New("未找到 Parquet 分片")
	}
	return files, nil
}

func (s *Service) recipeDownloadURL(r *http.Request, id string, j *recipeJob) (M, error) {
	q := r.URL.Query()
	d := recipeDownload{id: id, path: q.Get("artifact_path"), processor: q.Get("processor"), format: q.Get("format"), name: strings.TrimSpace(q.Get("filename")), expires: time.Now().Add(10 * time.Minute)}
	if d.format == "" {
		d.format = "jsonl"
	}
	if d.format != "jsonl" && d.format != "parquet" {
		return nil, errors.New("导出格式应为 JSONL 或 Parquet")
	}
	if !workspaceBaseName(d.name) || len(d.name) > 160 || strings.HasPrefix(d.name, ".") {
		d.name = "dataset"
	}
	if d.processor != "" {
		if !workspaceBaseName(d.processor) {
			return nil, badSeed
		}
		if len(d.processor)+len(d.name) < 236 {
			d.name += "-" + d.processor
		}
	}
	if j != nil {
		j.mu.Lock()
		ok := j.status == "completed" && (d.path == "" || d.path == j.artifact)
		d.path = j.artifact
		if d.path == "" && (d.format != "jsonl" || d.processor != "" && j.transformed[d.processor] == nil) {
			ok = false
		}
		j.mu.Unlock()
		if !ok {
			return nil, errors.New("该任务尚未完成或导出选项不可用")
		}
	}
	if d.path != "" || j == nil {
		path, meta, err := s.recipeArtifact(id, d.path, d.processor)
		if err != nil {
			return nil, err
		}
		d.path = path
		if d.format == "parquet" {
			dir, err := s.recipeDirectory(path)
			if err != nil {
				return nil, err
			}
			defer dir.Close()
			d.files, err = recipeShards(dir, d.processor)
			if err != nil {
				return nil, err
			}
			if d.processor == "" && filepath.Base(path) == "recipe_bq_"+id {
				for _, raw := range list(meta["processors"]) {
					name, _ := raw.(string)
					if name == "" || !workspaceBaseName(name) {
						return nil, badSeed
					}
					more, e := recipeShards(dir, name)
					if e != nil {
						return nil, e
					}
					d.files = append(d.files, more...)
				}
			}
			if len(d.files) > 1 {
				d.format = "zip"
				if filepath.Base(path) == "recipe_bq_"+id {
					d.files = append(d.files, "metadata.json")
				}
			}
		}
	}
	d.name += "." + d.format
	token := randomID()
	s.recipes.mu.Lock()
	defer s.recipes.mu.Unlock()
	for k, v := range s.recipes.downloads {
		if time.Now().After(v.expires) {
			delete(s.recipes.downloads, k)
		}
	}
	if len(s.recipes.downloads) >= 128 {
		return nil, errors.New("请求过多，请稍后重试")
	}
	s.recipes.downloads[token] = d
	return M{"path": "/jobs/" + id + "/download?token=" + token, "filename": d.name}, nil
}

// Downloads use a short-lived single-use handle. A caller cannot swap the
// job, export format or filesystem path between the dialog and the transfer.
func (s *Service) downloadRecipe(w http.ResponseWriter, r *http.Request, id string) (any, error) {
	token := r.URL.Query().Get("token")
	s.recipes.mu.Lock()
	d, ok := s.recipes.downloads[token]
	if ok && d.id == id {
		delete(s.recipes.downloads, token)
	}
	s.recipes.mu.Unlock()
	if !ok || d.id != id || time.Now().After(d.expires) {
		return recipeFailure(w, 403, "下载授权已失效，请重新导出")
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": d.name}))
	if d.path == "" {
		j := s.currentRecipe()
		if j == nil || j.id != id {
			return recipeFailure(w, 404, "预览已替换")
		}
		j.mu.Lock()
		rows := j.samples
		if d.processor != "" {
			rows = j.transformed[d.processor]
		}
		rows = slices.Clone(rows)
		j.mu.Unlock()
		return writeRecipeJSONL(w, rows)
	}
	_, _, err := s.recipeArtifact(id, d.path, d.processor)
	if err != nil {
		return nil, err
	}
	dir, e := s.recipeDirectory(d.path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	if d.format == "zip" {
		w.Header().Set("Content-Type", "application/zip")
		z := zip.NewWriter(w)
		for _, name := range d.files {
			if r.Context().Err() != nil || !s.owner() {
				panic(http.ErrAbortHandler)
			}
			if err = zipRecipeFile(z, dir, name); err != nil {
				panic(http.ErrAbortHandler)
			}
		}
		if z.Close() != nil {
			panic(http.ErrAbortHandler)
		}
		return nil, sent
	}
	name := recipeDataPath(d.processor, "data.jsonl")
	kind := "application/x-ndjson"
	if d.format == "parquet" {
		name = d.files[0]
		kind = "application/vnd.apache.parquet"
	}
	f, e := openWorkspaceFile(dir, name)
	if errors.Is(e, os.ErrNotExist) && d.format == "jsonl" && d.processor == "" && filepath.Base(d.path) != "recipe_bq_"+id {
		w.Header().Set("Content-Type", kind)
		started := false
		err := recipeParquetRows(r.Context(), dir, newDatasetRows(0, false), 0, func(v M) error {
			b, err := json.Marshal(v)
			if err != nil || len(b) > datasetMaxRecord {
				return errors.New("无法导出该数据行")
			}
			started = true
			_, err = w.Write(append(b, '\n'))
			return err
		})
		if err != nil {
			if started {
				panic(http.ErrAbortHandler)
			}
			return nil, err
		}
		return nil, sent
	}
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return nil, e
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if _, e = io.CopyN(w, f, st.Size()); e != nil {
		panic(http.ErrAbortHandler)
	}
	return nil, sent
}

func recipeParquetRows(ctx context.Context, dir *os.Root, rows *datasetRows, offset int, visit func(M) error) error {
	files, err := recipeShards(dir, "")
	if err != nil {
		return err
	}
	for _, name := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		f, err := openWorkspaceFile(dir, name)
		if err != nil {
			return err
		}
		st, err := f.Stat()
		if err == nil {
			err = rows.parquetRows(ctx, f, st.Size(), max(0, int64(offset)-rows.total), visit)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func writeRecipeJSONL(w http.ResponseWriter, rows []json.RawMessage) (any, error) {
	w.Header().Set("Content-Type", "application/x-ndjson")
	for _, row := range rows {
		if _, e := w.Write(row); e != nil {
			return nil, sent
		}
		if _, e := fmt.Fprintln(w); e != nil {
			return nil, sent
		}
	}
	return nil, sent
}

func zipRecipeFile(z *zip.Writer, dir *os.Root, name string) error {
	f, e := openWorkspaceFile(dir, name)
	if e != nil {
		return e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil {
		return e
	}
	entry, e := z.CreateHeader(&zip.FileHeader{Name: filepath.ToSlash(name), Method: zip.Store})
	if e != nil {
		return e
	}
	_, e = io.CopyN(entry, f, st.Size())
	return e
}
