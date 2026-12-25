// Package native serves the local owner workspace behind the desktop gateway.
// Remote sessions never construct a Service.
package native

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/studio"

	_ "github.com/mattn/go-sqlite3"
)

type M = map[string]any

func str(m M, k string) string { v, _ := m[k].(string); return v }

func num(m M, k string) int {
	switch v := m[k].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	}
	return 0
}

func obj(v any) M {
	m, _ := v.(M)
	if m == nil {
		return M{}
	}
	return m
}

func list(v any) []any { a, _ := v.([]any); return a }

func encode(v any) string { b, _ := json.Marshal(v); return string(b) }

func now() int64 { return time.Now().UnixMilli() }

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, status int, err error) { respond(w, status, M{"detail": err.Error()}) }

var pass = errors.New("Studio route")
var sent = errors.New("stream handled")

type Service struct {
	transfers                    chan struct{}
	bandwidth                    bandwidth
	credentials                  credentialEnvelope
	msDetail                     msSnapshot
	scheduler                    *taskScheduler
	ctx                          context.Context
	cancel                       context.CancelFunc
	root                         string
	cfg                          studio.Config
	db                           *sql.DB
	log                          func(string)
	mu                           sync.Mutex
	wg                           sync.WaitGroup
	closing                      bool
	settingsMu, scanMu, engineMu sync.Mutex
	historyMu                    sync.Mutex
	latest                       studio.Release
	releaseCheck                 *releaseCheck
	fetchLatest                  func(context.Context) (studio.Release, error)
	ToolClient                   func(context.Context) (*studio.Client, error)
	version, versionDir          string
	update                       M
	models                       []*server
	loading                      *loading
	active                       map[string]*generation
	runs                         map[string]*run
	jobs                         map[string]*download
	generation                   int64
	scanTime                     time.Time
	scanned                      []weight
	monitor                      monitor
	fileLocks                    [32]chan struct{}
}

func openDB(path string) (*sql.DB, error) {
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		return nil, e
	}
	f, e := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	f.Close()
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(path)}
	db, e := sql.Open("sqlite3", u.String()+"?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on&_txlock=immediate")
	if e == nil {
		db.SetMaxOpenConns(1)
	}
	return db, e
}

func New(parent context.Context, root string, cfg studio.Config, log func(string)) (*Service, error) {
	db, e := openDB(filepath.Join(root, "studio", "studio.db"))
	if e != nil {
		return nil, e
	}
	if _, e = db.Exec(schema); e == nil {
		e = ownerSchema(db)
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	// Only turns explicitly marked by this backend can be recovered.
	// A crash may leave the most recent checkpoint without a terminal event.
	if _, e = db.Exec(`UPDATE chat_messages
 SET metadata_json=json_remove(json_set(metadata_json,'$.generationStatus','failed','$.generationSettled',json('true'),'$.incomplete.reason','interrupted'),'$.bqNativePending')
 WHERE metadata_json LIKE '%"bqNativePending":true%' AND json_valid(metadata_json)
 AND json_extract(metadata_json,'$.bqNativePending')=1 AND json_extract(metadata_json,'$.generationSettled')=0`); e != nil {
		cancel()
		db.Close()
		return nil, e
	}
	s := &Service{
		transfers: make(chan struct{}, transferWorkers),
		root:      root, fetchLatest: studio.Latest,
		cfg:        cfg,
		ctx:        ctx,
		cancel:     cancel,
		db:         db,
		log:        log,
		jobs:       map[string]*download{},
		active:     map[string]*generation{},
		runs:       map[string]*run{},
		generation: now(),
		update:     M{"state": "idle"},
	}
	var last int64
	if err := db.QueryRow("SELECT COALESCE(MAX(generation),0) FROM bq_download_history").Scan(&last); err != nil {
		db.Close()
		cancel()
		return nil, err
	}
	s.generation = max(last, s.generation)
	for i := range s.fileLocks {
		s.fileLocks[i] = make(chan struct{}, 1)
	}
	return s, nil
}

func (s *Service) ModelState() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.models), s.loading != nil
}

func (s *Service) Busy() bool {
	if s.scheduler != nil && s.scheduler.busy.Load() {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.loading != nil || len(s.active) > 0 || s.update["state"] == "running" {
		return true
	}
	for _, d := range s.jobs {
		if d.working() {
			return true
		}
	}
	return false
}

func (s *Service) Close() {
	s.cancel()
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.wg.Wait()
	s.mu.Lock()
	for _, j := range s.runs {
		if j.expiry != nil {
			j.expiry.Stop()
		}
	}
	s.runs = nil
	s.mu.Unlock()
	s.db.Close()
}

func (s *Service) Handle(w http.ResponseWriter, r *http.Request, c *studio.Client, pid int) bool {
	s.mu.Lock()
	if s.closing {
		s.mu.Unlock()
		http.Error(w, "正在退出", 503)
		return true
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()
	p := strings.TrimPrefix(r.URL.Path, "/api/")
	if p == "scheduled-tasks" || strings.HasPrefix(p, "scheduled-tasks/") {
		return s.tasksHTTP(w, r, strings.TrimPrefix(p, "scheduled-tasks"), c)
	}
	m := M{}
	// Preserve the original body when a shared endpoint belongs to Studio.
	if r.Body != nil && r.Body != http.NoBody && r.Method != "GET" && (strings.HasPrefix(p, "providers/") || strings.HasPrefix(p, "inference/") || strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "hub/") || strings.HasPrefix(p, "chat/") || strings.HasPrefix(p, "settings/") || strings.HasPrefix(p, "llama/") || strings.HasPrefix(p, "picker/") || strings.HasPrefix(p, "models/")) && strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") && !strings.HasPrefix(p, "hub/datasets/") {
		b, e := io.ReadAll(io.LimitReader(r.Body, (128<<20)+1))
		if e != nil || len(b) > 128<<20 {
			http.Error(w, "请求过大或已中断", 413)
			return true
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		if len(b) > 0 && (json.Unmarshal(b, &m) != nil || m == nil) {
			if strings.HasPrefix(p, "providers/") || ModelTransfer(p) || strings.HasPrefix(p, "inference/") || strings.HasPrefix(p, "/v1/") {
				http.Error(w, "无效 JSON 请求", 400)
				return true
			}
			return false
		}
	}
	v, e := s.route(w, r, p, m, c, pid)
	switch e {
	case pass:
		return false
	case sent:
		return true
	case nil:
		respond(w, 200, v)
	default:
		fail(w, 400, e)
	}
	return true
}

func (s *Service) route(w http.ResponseWriter, r *http.Request, p string, m M, c *studio.Client, pid int) (any, error) {
	switch p {
	case sttRoute, sttRoute + "/cancel", sttRoute + "-status":
		return s.speechTransfer(r, p, m)
	case "system", "system/live", "system/hardware":
		if c != nil && r.Header.Get("X-BQ-Studio") == "1" && p == "system/hardware" {
			return nil, pass
		}
		return s.system(p, pid)
	case "health":
		if r.URL.Query().Get("detect_hardware") == "true" || r.Header.Get("X-BQ-Studio") == "1" {
			return nil, pass
		}
		source := s.source()
		if source == "modelscope" {
			return M{"status": "ok", "hub_source": "modelscope", "native": true, "modelscope_pages": msPages}, nil
		}
		return M{"status": "ok", "hub_source": source, "hub_proxy": "/api/hub/proxy/native", "native": true, "mirror": s.endpoint() != "https://huggingface.co"}, nil
	case "rag/knowledge-bases", "mcp/servers/":
		if c != nil || r.Header.Get("X-BQ-Studio") != "" || r.Method != "GET" {
			return nil, pass
		}
		return s.catalogResources(p)
	}
	if strings.HasPrefix(p, "characters/chats/") && r.Method == "GET" && c == nil {
		var exists bool
		s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM chat_scene WHERE thread_id=?)", strings.TrimPrefix(p, "characters/chats/")).Scan(&exists)
		if !exists {
			return nil, nil
		}
		r.Header.Set("X-BQ-Studio", "1")
	}
	switch {
	case strings.HasPrefix(p, "llama/"):
		return s.engine(r, p, m)
	case strings.HasPrefix(p, "settings/"):
		return s.settings(r, p, m, c)
	case strings.HasPrefix(p, "providers/"):
		return s.providers(r, strings.TrimPrefix(p, "providers/"), m, c)
	case strings.HasPrefix(p, "chat/"):
		if c != nil && p == "chat/projects" {
			return nil, pass
		}
		return s.history(r, p, m)
	case strings.HasPrefix(p, "hub/"), strings.HasPrefix(p, "models/"):
		return s.hub(w, r, p, m, c)
	case strings.HasPrefix(p, "inference/"), strings.HasPrefix(p, "/v1/"), strings.HasPrefix(p, "picker/"):
		return s.inference(w, r, p, m, c)
	}
	return nil, pass
}

func merged(c *studio.Client, r *http.Request, field string, rows []M) []M {
	if c == nil {
		return rows
	}
	var more map[string]json.RawMessage
	if e := c.Get(r.Context(), r.URL.RequestURI(), &more); e == nil {
		var data []M
		if json.Unmarshal(more[field], &data) == nil {
			for _, v := range data {
				if v["model_format"] != "gguf" && v["is_gguf"] != true {
					rows = append(rows, v)
				}
			}
		}
	}
	return rows
}
