package native

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"bqtrain/internal/hostenv"
)

//go:embed embedding_worker.py
var embeddingScript string

const embeddingSetting = "bq_local_embeddings"

type embeddingState struct {
	// A single encoder owns its pipe. Never hold the workspace DB open during
	// model loading, inference or the wait for another batch.
	gate    chan struct{}
	release func()
	worker  atomic.Pointer[encoder]
	sync.Mutex
	cancel context.CancelFunc
	job    M
}
type encoder struct {
	id      string
	cancel  context.CancelFunc
	input   io.WriteCloser
	replies chan embedResult
}
type embedResult struct {
	Dimension int
	Tokens    int
	Vectors   [][]byte
	Error     string
}

func (s *Service) initEmbedding() error {
	s.embedding.gate = make(chan struct{}, 1)
	_, e := s.db.Exec(`CREATE TABLE IF NOT EXISTS bq_semantic_vectors(
        chunk TEXT PRIMARY KEY REFERENCES bq_chunks(id) ON DELETE CASCADE,
        model TEXT NOT NULL, value BLOB NOT NULL)`)
	return e
}
func (s *Service) encoderID() string {
	if w := s.embedding.worker.Load(); w != nil {
		return w.id
	}
	return ""
}
func (s *Service) lockEncoder(ctx context.Context) error {
	select {
	case s.embedding.gate <- struct{}{}:
		release, e := s.compute.reserve(ctx, "embedding", false, false, nil)
		if e != nil {
			<-s.embedding.gate
			return e
		}
		s.embedding.release = release
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (s *Service) unlockEncoder() {
	s.embedding.release()
	s.embedding.release = nil
	<-s.embedding.gate
}
func (s *Service) stopEncoder() {
	if worker := s.embedding.worker.Swap(nil); worker != nil {
		worker.cancel()
	}
}
func (s *Service) newEncoder(cfg M) (*encoder, error) {
	py := s.TrainingPython()
	if py == "" {
		return nil, errors.New("请选择已安装 sentence-transformers 的训练解释器")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	cmd := exec.CommandContext(ctx, py, "-IBu", "-c", embeddingScript)
	cmd.Dir = s.root
	cmd.Env = append(workerEnvironment(py, s.root, s.cache(), recipeHub), "HF_HUB_OFFLINE=1", "TRANSFORMERS_OFFLINE=1")
	prepareMCP(cmd)
	cmd.WaitDelay = 2 * time.Second
	in, e := cmd.StdinPipe()
	if e != nil {
		cancel()
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		cancel()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		cancel()
		in.Close()
		out.Close()
		return nil, e
	}
	w := &encoder{id: str(cfg, "id"), cancel: cancel, input: in, replies: make(chan embedResult, 1)}
	s.wg.Go(func() {
		defer close(w.replies)
		defer s.embedding.worker.CompareAndSwap(w, nil)
		defer cmd.Wait()
		defer cancel()
		scanner := bufio.NewScanner(out)
		scanner.Buffer(make([]byte, 65536), 16<<20)
		for scanner.Scan() {
			var reply embedResult
			if json.Unmarshal(scanner.Bytes(), &reply) != nil {
				return
			}
			select {
			case w.replies <- reply:
			case <-ctx.Done():
				return
			}
		}
	})
	if _, e = io.WriteString(in, encode(cfg)+"\n"); e != nil {
		cancel()
		return nil, e
	}
	return w, nil
}
func (w *encoder) batch(ctx context.Context, input []string) (embedResult, error) {
	var reply embedResult
	abort := context.AfterFunc(ctx, w.cancel)
	defer abort()
	if _, e := io.WriteString(w.input, encode(input)+"\n"); e != nil {
		w.cancel()
		return reply, errors.New("嵌入进程已停止")
	}
	select {
	case <-ctx.Done():
		w.cancel()
		return reply, ctx.Err()
	case value, ok := <-w.replies:
		reply = value
		if !ok {
			return reply, errors.New("嵌入进程已退出，请检查解释器、模型和设备")
		}
	}
	if reply.Error != "" {
		w.cancel()
		return reply, errors.New(hostenv.SafeLine(reply.Error))
	}
	if len(reply.Vectors) != len(input) || reply.Dimension <= 0 || reply.Dimension > 32768 {
		return reply, errors.New("嵌入结果维度无效")
	}
	for _, v := range reply.Vectors {
		if len(v) != 4*reply.Dimension {
			return reply, errors.New("嵌入结果长度无效")
		}
		for i := 0; i < len(v); i += 4 {
			f := math.Float32frombits(binary.LittleEndian.Uint32(v[i:]))
			if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) {
				return reply, errors.New("嵌入结果不是有限值")
			}
		}
	}
	return reply, nil
}
func (s *Service) encodeTexts(ctx context.Context, cfg M, texts []string) ([][]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if e := s.lockEncoder(ctx); e != nil {
		return nil, e
	}
	defer s.unlockEncoder()
	id := str(cfg, "id")
	if id == "" || obj(s.get(embeddingSetting, nil))["id"] != id {
		return nil, errors.New("嵌入模型已改变，请重试")
	}
	w := s.embedding.worker.Load()
	if w == nil || w.id != id {
		s.stopEncoder()
		worker, e := s.newEncoder(cfg)
		if e != nil {
			return nil, e
		}
		w = worker
		s.embedding.worker.Store(w)
	}
	reply, e := w.batch(ctx, texts)
	if e != nil || reply.Dimension != num(cfg, "dimensions") {
		s.stopEncoder()
		if e != nil {
			return nil, e
		}
		return nil, errors.New("模型维度已改变，请重新选择模型")
	}
	return reply.Vectors, nil
}

// Inspect local metadata without starting Python, changing the active
// encoder or following a model identifier to an online repository.
func resolveEmbedding(path string) (M, error) {
	if !filepath.IsAbs(path) || path == filepath.Dir(path) {
		return nil, errors.New("请选择本地嵌入模型目录")
	}
	if info, e := os.Stat(path); e != nil || !info.IsDir() {
		return nil, errors.New("嵌入模型目录不存在")
	}
	config := configAt(join(path, "config.json"))
	adapter := configAt(join(path, "adapter_config.json"))
	if adapter == nil && config == nil && len(smallFile(join(path, "modules.json"))) == 0 {
		return nil, errors.New("目录中没有嵌入模型或适配器配置")
	}
	report := M{"path": path, "backend": "sentence-transformers", "is_adapter": adapter != nil, "local": true}
	if adapter != nil {
		base := str(adapter, "base_model_name_or_path")
		if !filepath.IsAbs(base) || base == path {
			return nil, errors.New("嵌入适配器需要一个本机基座目录")
		}
		if info, e := os.Stat(base); e != nil || !info.IsDir() {
			return nil, errors.New("嵌入适配器基座不可用")
		}
		if f, e := os.Stat(join(path, "adapter_model.safetensors")); e != nil || !f.Mode().IsRegular() || f.Size() == 0 {
			return nil, errors.New("缺少嵌入适配器权重")
		}
		report["base_model"] = base
		config = configAt(join(base, "config.json"))
	}
	if kind := str(config, "model_type"); kind != "" {
		report["model_type"] = kind
	}
	return report, nil
}

func (s *Service) embeddingConfig(r *http.Request, p string, m M) (M, error) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if r.Method != "GET" {
		if e := s.lockEncoder(ctx); e != nil {
			return nil, e
		}
		defer s.unlockEncoder()
	}
	cfg := obj(s.get(embeddingSetting, nil))
	switch r.Method + " " + p {
	case "GET settings/embedding-model/resolve":
		return resolveEmbedding(filepath.Clean(r.URL.Query().Get("model")))
	case "GET settings/embedding-model":
	case "POST settings/embedding-model/unload":
		s.stopEncoder()
	case "DELETE settings/embedding-model":
		if e := s.set(embeddingSetting, M{}); e != nil {
			return nil, e
		}
		cfg = M{}
		s.stopEncoder()
		if _, e := s.db.Exec("DELETE FROM bq_semantic_vectors"); e != nil {
			return nil, e
		}
	case "PUT settings/embedding-model":
		path := filepath.Clean(str(m, "path"))
		device := str(m, "device")
		if device == "" {
			device = "cpu"
		}
		if device != "cpu" && !(device == "mps" && runtime.GOOS == "darwin" && runtime.GOARCH == "arm64") &&
			!(device == "cuda" && s.training.device == "cuda") {
			return nil, errors.New("设备不可用")
		}
		if _, err := resolveEmbedding(path); err != nil {
			return nil, err
		}
		cfg = M{"id": "embedding-" + randomID()[:12], "path": path, "device": device}
		worker, e := s.newEncoder(cfg)
		if e != nil {
			return nil, e
		}
		reply, e := worker.batch(ctx, []string{"BQTrain"})
		if e != nil {
			worker.cancel()
			return nil, e
		}
		cfg["dimensions"] = reply.Dimension
		if e = s.set(embeddingSetting, cfg); e != nil {
			worker.cancel()
			return nil, e
		}
		s.stopEncoder()
		s.embedding.worker.Store(worker)
	default:
		return nil, pass
	}
	cfg["loaded"] = s.encoderID() != ""
	cfg["devices"] = []string{"cpu"}
	if runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		cfg["devices"] = []string{"cpu", "mps"}
	} else if s.training.device == "cuda" {
		cfg["devices"] = []string{"cpu", "cuda"}
	}
	if str(cfg, "id") == "" {
		cfg["backend"] = "native"
		cfg["dimensions"] = dims
		cfg["device"] = "cpu"
	} else {
		cfg["backend"] = "sentence-transformers"
	}
	return cfg, nil
}

// Only missing chunks are encoded. A model change invalidates the old rows by
// ID. A document edit or delete cascades from bq_chunks.
func (s *Service) indexVectors(ctx context.Context, cfg M, chunks []M, progress func(int)) error {
	queue := []M{}
	for _, ch := range chunks {
		v, _ := ch["semantic"].([]byte)
		if len(v) != 4*num(cfg, "dimensions") {
			queue = append(queue, ch)
		}
	}
	for len(queue) > 0 {
		part := queue[:min(32, len(queue))]
		texts := make([]string, len(part))
		for i, ch := range part {
			texts[i] = str(ch, "text")
		}
		vectors, e := s.encodeTexts(ctx, cfg, texts)
		if e != nil {
			return e
		}
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		for i, ch := range part {
			ch["semantic"] = vectors[i]
			_, e = tx.ExecContext(ctx, `INSERT OR REPLACE INTO bq_semantic_vectors(chunk,model,value)
            SELECT id,?,? FROM bq_chunks WHERE id=? AND content=?
            AND EXISTS(SELECT 1 FROM app_settings WHERE key=? AND json_extract(value_json,'$.id')=?)`,
				cfg["id"], vectors[i], ch["chunkId"], ch["text"], embeddingSetting, cfg["id"])
			if e != nil {
				tx.Rollback()
				return e
			}
		}
		if e = tx.Commit(); e != nil {
			return e
		}
		queue = queue[len(part):]
		if progress != nil {
			progress(len(chunks) - len(queue))
		}
	}
	return nil
}

func (s *Service) semanticHits(
	ctx context.Context,
	cfg M,
	query string,
	hits []M,
	hybrid bool,
	threshold float64,
) ([]M, error) {
	if len(hits) == 0 {
		return hits, nil
	}
	if e := s.indexVectors(ctx, cfg, hits, nil); e != nil {
		return nil, e
	}
	vectors, e := s.encodeTexts(ctx, cfg, []string{query})
	if e != nil {
		return nil, e
	}
	q := vectors[0]
	valid := hits[:0]
	for _, ch := range hits {
		v, _ := ch["semantic"].([]byte)
		delete(ch, "semantic")
		if len(v) != len(q) {
			continue
		}
		var score float64
		for i := 0; i < len(q); i += 4 {
			a, b := math.Float32frombits(
				binary.LittleEndian.Uint32(v[i:]),
			), math.Float32frombits(
				binary.LittleEndian.Uint32(q[i:]),
			)
			score += float64(a) * float64(b)
		}
		if hybrid {
			score = .7*score + .3*ch["score"].(float64)
		}
		if score > 0 && score >= threshold {
			ch["score"] = min(1, score)
			valid = append(valid, ch)
		}
	}
	return valid, nil
}

// Page by stable chunk ID. Close every set of rows before running the
// encoder, which needs its own short DB transaction to save a batch.
func (s *Service) rebuildVectors(ctx context.Context, cfg M, total int, progress func(int)) error {
	cursor := ""
	done := 0
	for done < total {
		rows, err := s.db.QueryContext(ctx, `SELECT c.id,c.content FROM bq_chunks c
			LEFT JOIN bq_semantic_vectors v ON c.id=v.chunk AND v.model=?
			WHERE c.id>? AND v.chunk IS NULL ORDER BY c.id LIMIT ?`, cfg["id"], cursor, min(64, total-done))
		if err != nil {
			return err
		}
		chunks := []M{}
		for rows.Next() {
			var text string
			if err = rows.Scan(&cursor, &text); err != nil {
				break
			}
			chunks = append(chunks, M{"chunkId": cursor, "text": text})
		}
		if err == nil {
			err = rows.Err()
		}
		rows.Close()
		if err != nil {
			return err
		}
		if len(chunks) == 0 {
			break
		}
		err = s.indexVectors(ctx, cfg, chunks, func(count int) { progress(done + count) })
		if err != nil {
			return err
		}
		done += len(chunks)
	}
	return nil
}

func (s *Service) reembed(r *http.Request, path string) (M, error) {
	state := &s.embedding
	cfg := obj(s.get(embeddingSetting, nil))
	enabled := str(cfg, "id") != ""
	var stale, total int
	if enabled {
		if e := s.db.QueryRow(`SELECT count(DISTINCT c.doc),count(*) FROM bq_chunks c LEFT JOIN bq_semantic_vectors v ON c.id=v.chunk AND v.model=? WHERE v.chunk IS NULL`, cfg["id"]).Scan(&stale, &total); e != nil {
			return nil, e
		}
	}
	state.Lock()
	defer state.Unlock()
	switch r.Method + " " + path {
	case "GET reembed":
	case "POST reembed/cancel":
		if state.cancel != nil {
			state.cancel()
		}
	case "POST reembed":
		if !enabled {
			return nil, errors.New("内置检索器已自动索引")
		}
		if state.cancel != nil {
			return nil, errors.New("正在更新嵌入索引")
		}
		ctx, cancel := context.WithCancel(s.ctx)
		state.cancel = cancel
		state.job = M{"status": "running", "done": 0, "total": total}
		s.wg.Go(func() {
			defer cancel()
			e := s.rebuildVectors(ctx, cfg, total, func(n int) { state.Lock(); state.job["done"] = n; state.Unlock() })
			state.Lock()
			defer state.Unlock()
			state.cancel = nil
			state.job["status"] = "completed"
			if ctx.Err() != nil {
				state.job["status"] = "cancelled"
			} else if e != nil {
				state.job["status"] = "failed"
				state.job["error"] = e.Error()
			}
		})
	default:
		return nil, pass
	}
	return M{"staleDocuments": stale, "job": maps.Clone(state.job)}, nil
}

func (s *Service) embeddingAPI(w http.ResponseWriter, r *http.Request, grant apiGrant) {
	if r.Method != "POST" {
		apiError(w, 405, "method_not_allowed", "Use POST")
		return
	}
	var m M
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if e != nil || json.Unmarshal(raw, &m) != nil {
		apiError(w, 400, "invalid_request", "Expected a JSON request up to 1 MiB")
		return
	}
	model := str(m, "model")
	if model == "" || model != s.encoderID() || !grant.allows(model) {
		apiError(w, 404, "model_not_found", "Model is not loaded")
		return
	}
	format := str(m, "encoding_format")
	if format != "" && format != "float" && format != "base64" || m["dimensions"] != nil {
		apiError(w, 400, "unsupported_parameter", "Use float or base64 and the native dimensions")
		return
	}
	input := list(m["input"])
	if text, ok := m["input"].(string); ok {
		input = []any{text}
	}
	if len(input) == 0 || len(input) > 32 {
		apiError(w, 400, "invalid_request", "Expected 1 to 32 texts")
		return
	}
	texts := make([]string, len(input))
	for i, value := range input {
		text, ok := value.(string)
		if !ok || len(text) > 32768 || strings.TrimSpace(text) == "" {
			apiError(w, 400, "invalid_request", "Expected non-empty strings up to 32 KiB")
			return
		}
		texts[i] = text
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if e = s.lockEncoder(ctx); e != nil {
		apiError(w, 503, "busy", "Encoder unavailable")
		return
	}
	defer s.unlockEncoder()
	encoder := s.embedding.worker.Load()
	if encoder == nil || encoder.id != model {
		apiError(w, 404, "model_not_found", "Model is not loaded")
		return
	}
	done := s.trackAPI(grant, "api-"+randomID(), r.URL.Path, model)
	result, e := encoder.batch(ctx, texts)
	if e != nil {
		done("failed", nil)
		apiError(w, 502, "engine_error", "Embedding failed")
		return
	}
	data := make([]M, len(result.Vectors))
	for i, vector := range result.Vectors {
		var value any
		if format == "base64" {
			value = base64.StdEncoding.EncodeToString(vector)
		} else {
			floats := make([]float32, result.Dimension)
			for j := range floats {
				floats[j] = math.Float32frombits(binary.LittleEndian.Uint32(vector[4*j:]))
			}
			value = floats
		}
		data[i] = M{"index": i, "object": "embedding", "embedding": value}
	}
	usage := M{"prompt_tokens": result.Tokens, "total_tokens": result.Tokens}
	done("completed", usage)
	respond(w, 200, M{"object": "list", "model": model, "data": data, "usage": usage})
}
