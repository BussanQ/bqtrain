package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (s *Service) currentRecipe() *recipeJob {
	s.recipes.mu.Lock()
	defer s.recipes.mu.Unlock()
	return s.recipes.current
}

func (s *Service) recipeJobHTTP(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	r = r.WithContext(ctx)
	switch r.Method + " " + p {
	case "POST validate":
		if _, err := compileRecipe(m); err != nil {
			return M{"valid": false, "errors": []M{{"message": err.Error()}}}, nil
		}
		return M{"valid": true, "errors": []M{}, "raw_detail": "配方结构校验通过，启动时检查数据源和模型连接。"}, nil
	case "GET models":
		return s.inference(w, r, "inference/loaded-models", m)
	case "GET providers":
		return s.recipeProviders()
	case "POST mcp/tools":
		return s.recipeTools(ctx, m)
	case "POST jobs":
		return s.startRecipe(w, m)
	case "GET jobs/current":
		if j := s.currentRecipe(); j != nil {
			return j.snapshot(), nil
		}
		if r.URL.Query().Get("optional") == "1" {
			return M{"status": "idle"}, nil
		}
		return recipeFailure(w, 404, "没有当前配方任务")
	}
	fields := strings.Split(p, "/")
	if len(fields) != 3 || fields[0] != "jobs" || !recipeID(fields[1]) {
		return recipeFailure(w, 404, "未知配方接口")
	}
	id := fields[1]
	j := s.currentRecipe()
	if j != nil && j.id != id {
		j = nil
	}
	action := r.Method + " " + fields[2]
	switch action {
	case "GET download-url":
		return s.recipeDownloadURL(r, id, j)
	case "GET download":
		return s.downloadRecipe(w, r, id)
	case "POST publish":
		return s.publishRecipe(ctx, id, j, m)
	case "GET dataset":
		return s.recipeData(r, id, j)
	}
	if j == nil {
		if r.URL.Query().Get("optional") == "1" {
			return M{"status": "idle"}, nil
		}
		return recipeFailure(w, 404, "没有当前配方任务")
	}
	switch action {
	case "GET status":
		return j.snapshot(), nil
	case "GET analysis":
		j.mu.Lock()
		data := j.analysis
		j.mu.Unlock()
		if data == nil {
			return recipeFailure(w, 409, "暂时没有统计结果")
		}
		return data, nil
	case "GET events", "POST events":
		return j.stream(ctx, w, r)
	case "POST cancel":
		j.mu.Lock()
		defer j.mu.Unlock()
		if !recipeTerminal(j.status) && j.status != "cancelling" && j.artifact == "" {
			j.status, j.stage = "cancelling", "正在取消任务"
			j.event(j.stage)
			j.cancel()
		}
		return j.snapshotLocked(), nil
	case "POST tool-confirm":
		return s.confirmTool(
			"inference/tool-confirm",
			M{"approval_id": m["approval_id"], "session_id": j.id, "decision": m["decision"]},
		)
	}
	return recipeFailure(w, 404, "未知配方任务接口")
}

func recipeDataPath(processor, name string) string {
	if processor == "" {
		return name
	}
	return join("processors-outputs", processor, name)
}

// Treat a client-supplied artifact path only as a consistency check. A native
// job always resolves under the fixed dataset root and must own its metadata.
// Legacy outputs additionally require a saved execution with the exact path.
func (s *Service) recipeArtifact(id, path, processor string) (string, M, error) {
	if !workspaceBaseName(id) || processor != "" && !workspaceBaseName(processor) {
		return "", nil, badSeed
	}
	native := join(s.recipeDatasetsDir(), "recipe_bq_"+id)
	if path == "" {
		path = native
	}
	if path != native {
		if strings.HasPrefix(filepath.Base(path), "recipe_bq_") || processor != "" {
			return "", nil, badSeed
		}
		rs, e := rows(
			s.db,
			"SELECT record_json FROM data_recipe_executions WHERE id=? OR (json_valid(record_json) AND json_extract(record_json,'$.jobId')=?)",
			id,
			id,
		)
		if e != nil {
			return "", nil, e
		}
		matched := false
		for _, rec := range rs {
			m := obj(rec["record"])
			if (str(m, "artifactPath") == path || str(m, "artifact_path") == path) && m["status"] == "completed" {
				matched = true
				break
			}
		}
		if !matched {
			return "", nil, badSeed
		}
	}
	dir, e := s.recipeDirectory(path)
	if e != nil {
		return "", nil, errors.New("找不到已生成的数据集")
	}
	defer dir.Close()
	meta := M{}
	f, e := openWorkspaceFile(dir, "metadata.json")
	if e == nil {
		e = json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&meta)
		f.Close()
	}
	if e != nil && !(path != native && errors.Is(e, os.ErrNotExist)) {
		return "", nil, badSeed
	}
	if path == native && str(meta, "job_id") != id {
		return "", nil, badSeed
	}
	if processor != "" && !slices.Contains(list(meta["processors"]), any(processor)) {
		return "", nil, badSeed
	}
	return path, meta, nil
}

func (s *Service) recipeData(r *http.Request, id string, j *recipeJob) (M, error) {
	q := r.URL.Query()
	offset, e := strconv.Atoi(q.Get("offset"))
	if q.Get("offset") != "" && (e != nil || offset < 0 || offset > 10000000) {
		return nil, errors.New("无效的分页起点")
	}
	limit, e := strconv.Atoi(q.Get("limit"))
	if q.Get("limit") == "" {
		limit = 20
	} else if e != nil || limit < 1 || limit > 500 {
		return nil, errors.New("每页应为 1 到 500 行")
	}
	processor := q.Get("processor")
	path := q.Get("artifact_path")
	if j != nil {
		j.mu.Lock()
		if j.artifact == "" {
			defer j.mu.Unlock()
			samples := j.samples
			if processor != "" {
				samples = j.transformed[processor]
				if samples == nil {
					return nil, badSeed
				}
			}
			length := len(samples)
			page := slices.Clone(samples[min(length, offset):min(length, offset+limit)])
			if page == nil {
				page = []json.RawMessage{}
			}
			return M{"dataset": page, "total": length, "limit": limit, "offset": offset}, nil
		}
		path = j.artifact
		j.mu.Unlock()
	}
	path, meta, e := s.recipeArtifact(id, path, processor)
	if e != nil {
		return nil, e
	}
	dir, e := s.recipeDirectory(path)
	if e != nil {
		return nil, e
	}
	defer dir.Close()
	// Older recipe exports may have just the Parquet shards. Read the
	// authoritative row count from their footers, not imported JSON.
	if filepath.Base(path) != "recipe_bq_"+id {
		rows := newDatasetRows(limit, false)
		if e := recipeParquetRows(r.Context(), dir, rows, offset, rows.keep); e != nil {
			return nil, e
		}
		return M{"dataset": rows.rows, "total": rows.total, "limit": limit, "offset": offset}, nil
	}
	data, e := recipePage(r.Context(), dir, processor, offset, limit)
	if e != nil {
		return nil, e
	}
	return M{"dataset": data, "total": num(meta, "num_records"), "limit": limit, "offset": offset}, nil
}
