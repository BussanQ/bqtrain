package native

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"bqtrain/internal/recipe"
)

const recipeDocs = "unstructured-uploads"

var seedID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
var badSeed = errors.New("种子数据无效，文件可能已删除或不属于此工作区")

func (s *Service) recipeSeedHTTP(w http.ResponseWriter, r *http.Request, action string, m M) (any, error) {
	if r.Method == "GET" && action == "github/env-token" {
		return M{"has_token": githubSeedToken() != ""}, nil
	}
	if r.Method == "DELETE" {
		parts := strings.Split(action, "/")
		if len(parts) == 3 && parts[0] == "unstructured-file" && seedID.MatchString(parts[1]) &&
			seedID.MatchString(parts[2]) {
			block, e := s.datasetDir(join(recipeDocs, parts[1]), false)
			if e != nil {
				return nil, badSeed
			}
			defer block.Close()
			for _, suffix := range []string{".extracted.txt", ".meta.json"} {
				if e = block.Remove(parts[2] + suffix); e != nil && !errors.Is(e, os.ErrNotExist) {
					return nil, e
				}
			}
			return M{"deleted": true}, nil
		}
		if len(parts) == 2 && parts[0] == "unstructured-block" && len(parts[1]) == 32 && seedID.MatchString(parts[1]) {
			dir, e := s.datasetDir(recipeDocs, false)
			if e != nil {
				return nil, badSeed
			}
			defer dir.Close()
			return M{"deleted": true}, dir.RemoveAll(parts[1])
		}
		return nil, badSeed
	}
	if r.Method != "POST" {
		return recipeFailure(w, 405, "请求方法不支持")
	}
	size := 10
	if m["preview_size"] != nil {
		size = num(m, "preview_size")
	}
	if size < 1 || size > 50 || m["preview_size"] != nil && !recipeTime(m, "preview_size") {
		return nil, errors.New("预览行数应为 1 至 50")
	}
	switch action {
	case "upload-unstructured-file":
		return s.uploadRecipeDocument(w, r)
	case "inspect":
		name, subset, split := str(m, "dataset_name"), str(m, "subset"), str(m, "split")
		if split == "" {
			split = "train"
		}
		if !validRepo(name) {
			return nil, errors.New("请输入组织名/数据集名")
		}
		token := strings.TrimSpace(str(m, "hf_token"))
		if len(token) > 8192 || strings.ContainsAny(token, "\r\n\x00") {
			return nil, errors.New("Hugging Face 令牌无效")
		}
		sel := datasetSelection{name: name, subset: subset, split: split, preferLocal: true, hfToken: token}
		data, columns, key, err := s.inspectSeedSelection(r.Context(), sel, size)
		if err != nil {
			return nil, err
		}
		return M{
			"dataset_name":  name,
			"resolved_path": key,
			"columns":       columns,
			"preview_rows":  data,
			"subset":        subset,
			"split":         split,
		}, nil
	case "inspect-upload":
		if (m["content_base64"] != nil) == (m["file_ids"] != nil) {
			return nil, errors.New("请提供单个文件内容或一组已上传的文件")
		}
		if err := recipeBounds(m, "unstructured_chunk_size", 1, 20000); err != nil {
			return nil, err
		}
		if err := recipeBounds(m, "unstructured_chunk_overlap", 0, 20000); err != nil {
			return nil, err
		}
		if m["content_base64"] != nil {
			return s.inspectRecipeLegacy(w, r, m, size)
		}
		block := str(m, "block_id")
		files := list(m["file_ids"])
		if !seedID.MatchString(block) || len(files) == 0 || len(files) > 256 ||
			m["file_names"] != nil && len(list(m["file_names"])) != len(files) {
			return nil, badSeed
		}
		paths := []any{}
		for _, v := range files {
			file, _ := v.(string)
			if !seedID.MatchString(file) {
				return nil, badSeed
			}
			paths = append(paths, join(s.recipeDocsDir(), block, file+".extracted.txt"))
		}
		cfg := M{
			"paths":         paths,
			"chunk_size":    m["unstructured_chunk_size"],
			"chunk_overlap": m["unstructured_chunk_overlap"],
		}
		samples, total, e := s.documentSeeds(r.Context(), cfg, size)
		if e != nil {
			return nil, e
		}
		return M{
			"dataset_name":   block,
			"resolved_paths": paths,
			"resolved_path":  paths[0],
			"columns":        documentSeedColumns,
			"preview_rows":   samples,
			"total_rows":     total,
		}, nil
	}
	return recipeFailure(w, 404, "未知种子接口")
}

func (s *Service) recipeDocsDir() string {
	return join(s.root, s.dataDir, "assets", "datasets", recipeDocs)
}

func (s *Service) uploadRecipeDocument(w http.ResponseWriter, r *http.Request) (M, error) {
	r.Body = http.MaxBytesReader(w, r.Body, documentFileLimit+(1<<20))
	if err := r.ParseMultipartForm(2 << 20); err != nil {
		return nil, errors.New("请选择不超过 32 MiB 的文档")
	}
	defer r.MultipartForm.RemoveAll()
	f, h, e := r.FormFile("file")
	if e != nil {
		return nil, badSeed
	}
	defer f.Close()
	block := r.PostFormValue("block_id")
	name := filepath.Base(h.Filename)
	if !seedID.MatchString(block) || !workspaceBaseName(name) {
		return nil, badSeed
	}
	raw, e := io.ReadAll(io.LimitReader(f, documentFileLimit+1))
	if e != nil {
		return nil, e
	}
	return s.storeRecipeInput(
		r.Context(),
		block,
		documentInput{
			name:     name,
			raw:      raw,
			ocr:      r.PostFormValue("ocr") == "true",
			language: r.PostFormValue("ocr_language"),
			caption:  r.PostFormValue("caption") == "true",
			model:    r.PostFormValue("vision_model"),
		},
	)
}

func (s *Service) storeRecipeDocument(ctx context.Context, block, name string, raw []byte) (M, error) {
	return s.storeRecipeInput(ctx, block, documentInput{name: name, raw: raw})
}
func (s *Service) storeRecipeInput(ctx context.Context, block string, in documentInput) (M, error) {
	name, raw := in.name, in.raw
	if !documentExtension(name) && !imageDocument(name) {
		return nil, errors.New("不支持此种子文档类型")
	}
	text, e := s.documentBody(ctx, in)
	if e != nil {
		return nil, e
	}
	if !s.owner() {
		return nil, noAccess
	}
	id := randomID()[:32]
	dir, e := s.datasetDir(join(recipeDocs, block), true)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	entries, e := fs.ReadDir(dir.FS(), ".")
	if e != nil {
		return nil, e
	}
	total := int64(len(text))
	for _, f := range entries {
		info, e := f.Info()
		if e != nil {
			return nil, e
		}
		total += info.Size()
	}
	if total > 128<<20 || len(entries) >= 768 {
		return nil, documentTooLarge
	}
	meta := M{"original_filename": name, "size_bytes": len(raw)}
	if _, e = writeWorkspaceFile(dir, id+".meta.json", strings.NewReader(encode(meta)), 8192, ""); e != nil {
		return nil, e
	}
	if _, e = writeWorkspaceFile(dir, id+".extracted.txt", strings.NewReader(text), documentTextLimit, ""); e != nil {
		dir.Remove(id + ".meta.json")
		return nil, e
	}
	return M{"file_id": id, "filename": name, "status": "ok", "size_bytes": len(raw)}, nil
}

func (s *Service) inspectRecipeLegacy(w http.ResponseWriter, r *http.Request, m M, size int) (M, error) {
	name := str(m, "filename")
	if !workspaceBaseName(name) || len(str(m, "content_base64")) > base64.StdEncoding.EncodedLen(documentFileLimit) {
		return nil, badSeed
	}
	raw, e := base64.StdEncoding.DecodeString(str(m, "content_base64"))
	if e != nil {
		return nil, badSeed
	}
	if m["seed_source_type"] == "unstructured" {
		id := randomID()[:32]
		item, e := s.storeRecipeDocument(r.Context(), id, name, raw)
		if e != nil {
			return nil, e
		}
		path := join(s.recipeDocsDir(), id, str(item, "file_id")+".extracted.txt")
		data, total, e := s.documentSeeds(
			r.Context(),
			M{"path": path, "chunk_size": m["unstructured_chunk_size"], "chunk_overlap": m["unstructured_chunk_overlap"]},
			size,
		)
		return M{
			"dataset_name":  name,
			"resolved_path": path,
			"preview_rows":  data,
			"columns":       documentSeedColumns,
			"total_rows":    total,
		}, e
	}
	// A legacy upload must pass exactly the same checks as a dataset upload.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, e := form.CreateFormFile("file", name)
	if e != nil {
		return nil, e
	}
	if _, e = part.Write(raw); e != nil {
		return nil, e
	}
	if e = form.Close(); e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(r.Context(), "POST", "/api/hub/datasets/upload", &body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	uploaded, e := s.datasetUpload(w, req)
	if e != nil {
		return nil, e
	}
	path := str(uploaded, "stored_path")
	data, cols, e := s.datasetSeed(r.Context(), path, "", "", size)
	return M{"dataset_name": name, "resolved_path": path, "preview_rows": data, "columns": cols}, e
}

var documentSeedColumns = []string{"chunk_text", "source_file", "chunk_index"}

func (s *Service) documentSeeds(ctx context.Context, source M, preview int) ([]M, int, error) {
	width, overlap := 1200, 100
	if source["chunk_size"] != nil {
		width = num(source, "chunk_size")
		overlap = min(overlap, width/10)
	}
	if source["chunk_overlap"] != nil {
		overlap = num(source, "chunk_overlap")
	}
	if width < 1 || width > 20000 || overlap < 0 || overlap >= width ||
		source["chunk_size"] != nil && !recipeTime(source, "chunk_size") ||
		source["chunk_overlap"] != nil && !recipeTime(source, "chunk_overlap") {
		return nil, 0, errors.New("分块长度应为 1 至 20000，重叠长度需要小于分块长度")
	}
	paths := list(source["paths"])
	if len(paths) == 0 && str(source, "path") != "" {
		paths = []any{source["path"]}
	}
	if len(paths) == 0 || len(paths) > 256 {
		return nil, 0, badSeed
	}
	samples := []M{}
	total, used := 0, 0
	for _, v := range paths {
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		path, _ := v.(string)
		block := filepath.Base(filepath.Dir(path))
		id, ok := strings.CutSuffix(filepath.Base(path), ".extracted.txt")
		if !ok || !seedID.MatchString(block) || !seedID.MatchString(id) ||
			path != join(s.recipeDocsDir(), block, id+".extracted.txt") {
			return nil, 0, badSeed
		}
		text, name, e := s.recipeDocument(block, id)
		if e != nil {
			return nil, 0, e
		}
		chars := []rune(text)
		if len(chars) == 0 {
			continue
		}
		count := 1 + (max(0, len(chars)-width)+width-overlap-1)/(width-overlap)
		total += count
		for i := 0; i < count && (preview <= 0 || len(samples) < preview); i++ {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			start := i * (width - overlap)
			chunk := string(chars[start:min(start+width, len(chars))])
			used += len(chunk) + len(name) + 128
			if used > 128<<20 || len(samples) >= 500000 {
				return nil, 0, documentTooLarge
			}
			samples = append(samples, M{"source_file": name, "chunk_text": chunk, "chunk_index": i})
		}
	}
	if total == 0 {
		return nil, 0, documentUnreadable
	}
	return samples, total, nil
}

func (s *Service) recipeDocument(block, id string) (string, string, error) {
	dir, e := s.datasetDir(join(recipeDocs, block), false)
	if e != nil {
		return "", "", badSeed
	}
	defer dir.Close()
	meta, e := openWorkspaceFile(dir, id+".meta.json")
	if e != nil {
		return "", "", badSeed
	}
	defer meta.Close()
	var info M
	if json.NewDecoder(io.LimitReader(meta, 8192)).Decode(&info) != nil ||
		!workspaceBaseName(str(info, "original_filename")) {
		return "", "", badSeed
	}
	f, e := openWorkspaceFile(dir, id+".extracted.txt")
	if e != nil {
		return "", "", badSeed
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, documentTextLimit+1))
	if e != nil || len(raw) > documentTextLimit {
		return "", "", badSeed
	}
	return string(raw), str(info, "original_filename"), nil
}

func (s *Service) recipeSeeds(ctx context.Context, p *recipe.Plan, want int, progress func(M)) ([]M, error) {
	if p.Seed == nil {
		return []M{nil}, nil
	}
	source := obj(p.Seed["source"])
	var data []M
	var columns []string
	var err error
	limit := 0
	if p.Seed["sampling_strategy"] != "shuffle" && p.Seed["selection_strategy"] == nil {
		limit = want
	}
	switch source["seed_type"] {
	case "unstructured":
		data, _, err = s.documentSeeds(ctx, source, limit)
		columns = documentSeedColumns
	case "github_repo":
		reader := &githubReader{get: providerClient.Do, token: githubSeedToken(), emit: progress}
		data, err = reader.seeds(ctx, source, limit)
		columns = githubSeedColumns
	case "local", "hf":
		path := str(source, "path")
		if source["seed_type"] == "local" && !filepath.IsAbs(path) {
			return nil, badSeed
		}
		if source["seed_type"] == "hf" && !strings.HasPrefix(path, "hf://datasets/") &&
			!strings.HasPrefix(path, "datasets/") &&
			!validRepo(path) {
			return nil, badSeed
		}
		data, columns, err = s.datasetSeed(ctx, path, str(source, "subset"), str(source, "split"), limit)
	default:
		return nil, badSeed
	}
	if err != nil {
		return nil, err
	}
	if err = p.CheckSeed(columns); err != nil {
		return nil, err
	}
	return p.Select(data)
}
