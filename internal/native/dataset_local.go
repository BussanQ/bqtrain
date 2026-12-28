package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var datasetUploadID = regexp.MustCompile("^[0-9a-f]{32}_")
var datasetTooLarge = errors.New("数据文件超出上传限制")
var datasetColumnsTooLarge = errors.New("列式 JSON 文件上限为 8 MiB，请转换为 JSONL 后上传")
var datasetNotAllowed = errors.New("只能读取工作区数据集、已下载的仓库或通过本机对话框选择的数据文件")

func datasetFileName(name string) bool {
	if !workspaceBaseName(name) || strings.HasPrefix(name, ".") {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv", ".tsv", ".txt", ".json", ".jsonl", ".parquet", ".arrow":
		return true
	}
	return false
}

func (s *Service) datasetDir(sub string, create bool) (*os.Root, error) {
	root, err := os.OpenRoot(s.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir := join(workspaceDir, "assets", "datasets", sub)
	if create {
		if err = cacheDir(root, dir); err != nil {
			return nil, err
		}
	}
	return openWorkspaceDir(root, dir)
}

func (s *Service) datasetUploadDir() string {
	return join(s.root, workspaceDir, "assets", "datasets", "uploads")
}

func (d *datasetRows) readFile(ctx context.Context, f *os.File, name string) error {
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return datasetNotAllowed
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".arrow", ".parquet":
		return d.readColumnar(ctx, f, st.Size(), name)
	}
	return d.readText(ctx, f, name, d.preview && st.Size() <= datasetCountBytes)
}

// Absolute paths are lookup keys, not permissions. In particular, an imported
// recipe must not be able to point the reader at config.json or another user's
// files. A picker grant is bound to the file identity for this session only.
func (s *Service) localDataset(ctx context.Context, d *datasetRows, name string) error {
	glob := strings.HasSuffix(name, "/*.parquet")
	name = strings.TrimSuffix(name, "/*.parquet")
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return datasetNotAllowed
	}
	if !glob && filepath.Dir(name) == s.datasetUploadDir() && datasetFileName(filepath.Base(name)) {
		dir, err := s.datasetDir("uploads", false)
		if err != nil {
			return err
		}
		defer dir.Close()
		f, err := openWorkspaceFile(dir, filepath.Base(name))
		if err != nil {
			return err
		}
		defer f.Close()
		return d.readFile(ctx, f, name)
	}
	artifact := name
	if filepath.Base(artifact) == "parquet-files" {
		artifact = filepath.Dir(artifact)
	}
	if filepath.Dir(artifact) == s.recipeDatasetsDir() && strings.HasPrefix(filepath.Base(artifact), "recipe_") {
		dir, err := s.datasetDir(join("recipes", filepath.Base(artifact), "parquet-files"), false)
		if err != nil {
			return err
		}
		defer dir.Close()
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !datasetFileName(entry.Name()) || !strings.EqualFold(filepath.Ext(entry.Name()), ".parquet") {
				continue
			}
			f, err := openWorkspaceFile(dir, entry.Name())
			if err != nil {
				return err
			}
			err = d.readFile(ctx, f, entry.Name())
			f.Close()
			if err != nil {
				return err
			}
			if d.full() && !d.preview {
				break
			}
		}
		return nil
	}
	if glob || !datasetFileName(filepath.Base(name)) {
		return datasetNotAllowed
	}
	s.datasets.mu.Lock()
	granted := s.datasets.allowed[name]
	s.datasets.mu.Unlock()
	if granted == nil {
		return datasetNotAllowed
	}
	st, err := os.Lstat(name)
	if err != nil || !os.SameFile(st, granted) {
		return datasetNotAllowed
	}
	f, err := os.OpenFile(name, os.O_RDONLY|workspaceReadFlag, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(current, granted) {
		return datasetNotAllowed
	}
	return d.readFile(ctx, f, name)
}

func datasetRecipeItem(dir *os.Root, parent, name string) M {
	root, err := openWorkspaceDir(dir, name)
	if err != nil {
		return nil
	}
	defer root.Close()
	files, err := openWorkspaceDir(root, "parquet-files")
	if err != nil {
		return nil
	}
	defer files.Close()
	entries, err := fs.ReadDir(files.FS(), ".")
	if err != nil {
		return nil
	}
	var size int64
	for _, entry := range entries {
		if !datasetFileName(entry.Name()) || !strings.EqualFold(filepath.Ext(entry.Name()), ".parquet") {
			continue
		}
		st, err := entry.Info()
		if err == nil && st.Mode().IsRegular() {
			size += st.Size()
		}
	}
	st, err := root.Stat(".")
	if size == 0 || err != nil {
		return nil
	}
	item := M{
		"id":         name,
		"label":      name,
		"path":       join(parent, name, "parquet-files"),
		"updated_at": st.ModTime().Unix(),
		"source":     "recipe",
		"size_bytes": size,
	}
	f, err := openWorkspaceFile(root, "metadata.json")
	if err != nil {
		return item
	}
	defer f.Close()
	var meta M
	if json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&meta) != nil {
		return item
	}
	if label := strings.TrimSpace(str(meta, "name")); label != "" {
		item["label"] = label
	}
	info := M{}
	for _, key := range []string{"actual_num_records", "target_num_records", "total_num_batches", "num_completed_batches"} {
		if v, ok := meta[key].(float64); ok && v >= 0 {
			info[key] = v
		}
	}
	if n := info["actual_num_records"]; n != nil {
		item["rows"] = n
	} else if n = info["target_num_records"]; n != nil {
		item["rows"] = n
	}
	cols := []string{}
	for _, v := range list(meta["columns"]) {
		if col, ok := v.(string); ok {
			cols = append(cols, col)
		}
	}
	if len(cols) == 0 {
		cols = slices.Sorted(maps.Keys(obj(meta["schema"])))
	}
	if len(cols) == 0 {
		for _, v := range list(meta["column_statistics"]) {
			if col := str(obj(v), "column_name"); col != "" {
				cols = append(cols, col)
			}
		}
	}
	if len(cols) > 0 {
		info["columns"] = cols
	}
	item["metadata"] = info
	return item
}

func (s *Service) localDatasetItems() ([]M, error) {
	items := []M{}
	summaries, err := rows(s.db, "SELECT id,size,updated,count,columns_json FROM bq_dataset_uploads")
	if err != nil {
		return nil, err
	}
	byID := map[string]M{}
	for _, row := range summaries {
		byID[str(row, "id")] = row
	}
	for _, kind := range []string{"uploads", "recipes"} {
		dir, err := s.datasetDir(kind, false)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		defer dir.Close()
		entries, err := fs.ReadDir(dir.FS(), ".")
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if kind == "recipes" {
				if entry.IsDir() && strings.HasPrefix(name, "recipe_") {
					if v := datasetRecipeItem(dir, s.recipeDatasetsDir(), name); v != nil {
						items = append(items, v)
					}
				}
				continue
			}
			if !datasetFileName(name) {
				continue
			}
			st, err := entry.Info()
			if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
				continue
			}
			item := M{
				"id":         name,
				"label":      datasetUploadID.ReplaceAllString(name, ""),
				"path":       join(s.datasetUploadDir(), name),
				"source":     "upload",
				"updated_at": st.ModTime().Unix(),
				"size_bytes": st.Size(),
			}
			if info := byID[name]; info["size"] == st.Size() && info["updated"] == st.ModTime().UnixNano() {
				item["rows"] = info["count"]
				item["metadata"] = M{"columns": info["columns"]}
			}
			items = append(items, item)
		}
	}
	sort.SliceStable(items, func(i, j int) bool { return num(items[i], "updated_at") > num(items[j], "updated_at") })
	return items, nil
}

func (s *Service) deleteDatasetUpload(id string) (M, error) {
	if !datasetFileName(id) {
		return nil, errors.New("无效的数据集标识")
	}
	s.datasets.mu.Lock()
	defer s.datasets.mu.Unlock()
	dir, err := s.datasetDir("uploads", false)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	if st, err := dir.Lstat(id); err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("数据集不存在")
	}
	if err = dir.Remove(id); err != nil {
		return nil, err
	}
	_, err = s.db.Exec("DELETE FROM bq_dataset_uploads WHERE id=?", id)
	return M{"status": "deleted", "id": id}, err
}

func (s *Service) uploadBytes() int64 {
	mb, _ := s.get("max_upload_size_mb", nil).(float64)
	if mb < 1 || mb > 8192 {
		mb = 500
	}
	return int64(mb) << 20
}
func (s *Service) datasetUpload(w http.ResponseWriter, r *http.Request) (M, error) {
	maxBytes := s.uploadBytes()
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(1<<20))
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, errors.New("请用表单上传数据文件")
	}
	dir, err := s.datasetDir("uploads", true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	id := randomID()[:32]
	temp := id + ".part"
	f, err := dir.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	defer dir.Remove(temp)
	defer f.Close()
	name := ""
	fields := map[string]string{}
	var size int64
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		field := part.FormName()
		switch field {
		case "file":
			if name != "" {
				return nil, errors.New("每次只能上传一个文件")
			}
			name = strings.TrimSpace(part.FileName())
			if !datasetFileName(name) || len(name) > 219 {
				return nil, errors.New("数据文件名无效或格式不支持")
			}
			size, err = io.Copy(f, io.LimitReader(part, maxBytes+1))
			if err != nil {
				return nil, err
			}
			if size > maxBytes {
				return nil, datasetTooLarge
			}
		case "json_columns", "csv_delimiter":
			if _, ok := fields[field]; ok {
				return nil, errors.New("重复的上传选项")
			}
			value, err := io.ReadAll(io.LimitReader(part, 16))
			if err != nil {
				return nil, err
			}
			fields[field] = string(value)
		default:
			return nil, errors.New("未知的上传字段")
		}
	}
	if name == "" || size == 0 {
		return nil, errors.New("请选择非空的数据集文件")
	}
	columns, delimiter := fields["json_columns"], fields["csv_delimiter"]
	ext := strings.ToLower(filepath.Ext(name))
	if columns != "" && columns != "false" && (columns != "true" || ext != ".json") {
		return nil, errors.New("列式 JSON 选项只适用于 JSON 文件")
	}
	if delimiter != "" && delimiter != "," && (delimiter != ";" || ext != ".csv") {
		return nil, errors.New("CSV 分隔符无效")
	}
	if _, err = f.Seek(0, 0); err != nil {
		return nil, err
	}
	label := strings.TrimSuffix(name, filepath.Ext(name)) + ext
	d := newDatasetRows(10, true)
	if columns == "true" || delimiter == ";" {
		converted := id + ".converted"
		out, err := dir.OpenFile(converted, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		defer dir.Remove(converted)
		defer out.Close()
		if columns == "true" {
			if size > 8<<20 {
				return nil, datasetColumnsTooLarge
			}
			if err = d.transpose(r.Context(), f, out, maxBytes); err != nil {
				return nil, err
			}
			label = strings.TrimSuffix(label, ".json") + ".jsonl"
		} else {
			writer := csv.NewWriter(out)
			err = d.readCSV(r.Context(), &datasetRecordReader{source: datasetUTF8(f), left: datasetMaxRecord}, ';', true, writer)
			writer.Flush()
			if err != nil {
				return nil, err
			}
			if err = writer.Error(); err != nil {
				return nil, err
			}
		}
		temp, f = converted, out
	} else if err = d.readFile(r.Context(), f, label); err != nil {
		return nil, err
	}
	if len(d.rows) == 0 {
		return nil, errors.New("数据文件没有可用记录")
	}
	if err = f.Sync(); err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > maxBytes {
		return nil, datasetTooLarge
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	return s.publishDataset(r.Context(), dir, temp, name, label, st.Size(), d)
}

func (s *Service) publishDataset(
	ctx context.Context,
	dir *os.Root,
	temp, name, label string,
	size int64,
	d *datasetRows,
) (M, error) {
	s.datasets.mu.Lock()
	defer s.datasets.mu.Unlock()
	dest := randomID()[:32] + "_" + label
	existing, err := matchingDatasetUpload(ctx, dir, temp, label, size)
	if err != nil {
		return nil, err
	}
	if !s.owner() {
		return nil, noAccess
	}
	if existing != "" {
		dest = existing
	} else {
		if err = dir.Rename(temp, dest); err != nil {
			return nil, err
		}
	}
	if latest, e := dir.Lstat(dest); e == nil {
		var count any
		if !d.unknown {
			count = d.total
		}
		if _, e = s.db.Exec("INSERT OR REPLACE INTO bq_dataset_uploads(id,size,updated,count,columns_json) VALUES(?,?,?,?,?)", dest, latest.Size(), latest.ModTime().UnixNano(), count, encode(d.columns)); e != nil {
			s.log("数据集已保存，无法缓存样本统计")
		}
	}
	out := M{"filename": name, "stored_path": join(s.datasetUploadDir(), dest)}
	if !d.unknown {
		out["rows"] = d.total
	}
	return out, nil
}

func matchingDatasetUpload(ctx context.Context, dir *os.Root, temp, label string, size int64) (string, error) {
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return "", err
	}
	digest := func(name string) (string, error) {
		f, e := openWorkspaceFile(dir, name)
		if e != nil {
			return "", e
		}
		defer f.Close()
		h := sha256.New()
		for {
			if e := ctx.Err(); e != nil {
				return "", e
			}
			_, e = io.CopyN(h, f, 1<<20)
			if e == io.EOF {
				return string(h.Sum(nil)), nil
			}
			if e != nil {
				return "", e
			}
		}
	}
	var current string
	for _, entry := range entries {
		if !datasetUploadID.MatchString(entry.Name()) || entry.Name()[33:] != label {
			continue
		}
		st, e := entry.Info()
		if e != nil || !st.Mode().IsRegular() || st.Size() != size {
			continue
		}
		if current == "" {
			current, e = digest(temp)
			if e != nil {
				return "", e
			}
		}
		if hash, e := digest(entry.Name()); e == nil && hash == current {
			return entry.Name(), nil
		}
	}
	return "", ctx.Err()
}

// Pandas' columns orientation uses a row-indexed object per column. Keep the
// row order of the first column and align every other column by key.
func (d *datasetRows) transpose(ctx context.Context, input io.Reader, output io.Writer, maxBytes int64) error {
	dec := json.NewDecoder(datasetUTF8(input))
	dec.UseNumber()
	token, err := dec.Token()
	if err != nil || token != json.Delim('{') {
		return errors.New("列式 JSON 需要按列名组织的对象")
	}
	var indices []string
	values := map[string]M{}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || values[name] != nil {
			return errors.New("列式 JSON 列名重复或无效")
		}
		if err = d.addColumns([]string{name}); err != nil {
			return err
		}
		token, err = dec.Token()
		if err != nil || token != json.Delim('{') {
			return errors.New("列式 JSON 每一列需要包含行索引")
		}
		cells := M{}
		for dec.More() {
			key, err = dec.Token()
			index, ok := key.(string)
			if err != nil || !ok {
				return errors.New("列式 JSON 的行索引无效")
			}
			if _, exists := cells[index]; exists {
				return errors.New("列式 JSON 存在重复的行索引")
			}
			var cell any
			if err = dec.Decode(&cell); err != nil {
				return err
			}
			cells[index] = cell
			if len(values) == 0 {
				indices = append(indices, index)
			}
		}
		if _, err = dec.Token(); err != nil {
			return err
		}
		if len(cells) != len(indices) {
			return errors.New("列式 JSON 的行索引不一致")
		}
		values[name] = cells
	}
	if _, err = dec.Token(); err != nil {
		return err
	}
	if _, err = dec.Token(); err != io.EOF {
		return errors.New("列式 JSON 末尾有多余内容")
	}
	var written int64
	for _, index := range indices {
		if err = ctx.Err(); err != nil {
			return err
		}
		row := M{}
		for name, cells := range values {
			value, ok := cells[index]
			if !ok {
				return errors.New("列式 JSON 的行索引不一致")
			}
			row[name] = value
		}
		d.total++
		if err = d.keep(row); err != nil {
			return err
		}
		// Write columns in their original order. Encoding a Go map directly
		// would sort them, disagreeing with the upload summary.
		var line bytes.Buffer
		line.WriteByte('{')
		for i, name := range d.columns {
			if i != 0 {
				line.WriteByte(',')
			}
			key, _ := json.Marshal(name)
			cell, err := json.Marshal(row[name])
			if err != nil {
				return err
			}
			line.Write(key)
			line.WriteByte(':')
			line.Write(cell)
		}
		line.WriteString("}\n")
		written += int64(line.Len())
		if written > maxBytes {
			return datasetTooLarge
		}
		if _, err = line.WriteTo(output); err != nil {
			return fmt.Errorf("写入转换数据失败：%w", err)
		}
	}
	return nil
}
