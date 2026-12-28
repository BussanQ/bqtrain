// Package native serves the local owner workspace behind the desktop gateway.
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

	"bqtrain/internal/hostenv"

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

var pass = errors.New("unknown route")
var sent = errors.New("stream handled")

type Service struct {
	power         powerControl
	desktopClient desktopClientState
	subscriptions subscriptionHub
	editors       editorSessions
	mcpViews      connectorViews
	mcpAuth       connectorLogins
	mcpTransport  http.RoundTripper
	managed       managedState
	computer      computerState
	pages         pageTools
	switchMu      sync.Mutex
	startup       startupState
	reminders     reminderState
	helperPath    string
	xet           xetProbe
	compute       *computePool
	reviews       codeReviews
	sharing       struct {
		sync.Mutex
		slots chan struct{}
	}
	member                       *memberPolicy
	accountsOnline               sync.Map
	publishedTools               map[string]bool
	embedding                    embeddingState
	research                     researchState
	requests                     requestMonitor
	dataDir                      string
	training                     trainingState
	workspace                    workspaceState
	media                        mediaState
	datasets                     datasetState
	recipes                      recipeState
	agent                        agentHub
	public                       *http.Server
	idle                         time.Duration
	idleAPIOnly                  bool
	slots                        slotStore
	OwnerActive                  func() bool
	SaveTraining                 func(string, string) error
	SaveLlamaDir                 func(string) error
	transfers                    chan struct{}
	bandwidth                    bandwidth
	credentials                  credentialEnvelope
	msDetail                     msSnapshot
	scheduler                    *taskScheduler
	ctx                          context.Context
	cancel                       context.CancelFunc
	root                         string
	cfg                          hostenv.Config
	db                           *sql.DB
	Diagnostic                   func(string, string)
	log                          func(string)
	mu                           sync.Mutex
	wg                           sync.WaitGroup
	closing                      bool
	imports                      historyImports
	developer                    developerOptions
	settingsMu, scanMu, engineMu sync.Mutex
	historyMu                    sync.Mutex
	latest                       hostenv.Release
	llamaPreview                 hostenv.Release
	cancelLlama                  context.CancelFunc
	releaseCheck                 *releaseCheck
	fetchLatest                  func(context.Context) (hostenv.Release, error)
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

func New(parent context.Context, root string, cfg hostenv.Config, log func(string)) (*Service, error) {
	return openService(parent, root, cfg, log, nil)
}

func NewMember(parent context.Context, root string, cfg hostenv.Config, host *Service, id string) (*Service, error) {
	if host == nil || !host.MemberWorkspaceEnabled(id) {
		return nil, noAccess
	}
	return openService(parent, root, cfg, func(string) {}, &memberPolicy{host: host, id: id})
}

func openService(
	parent context.Context,
	root string,
	cfg hostenv.Config,
	log func(string),
	member *memberPolicy,
) (*Service, error) {
	// Keep existing file identities, paths and credentials intact on upgrade.
	dir, name := "workspace", "bqtrain.db"
	if _, err := os.Lstat(filepath.Join(root, dir, name)); os.IsNotExist(err) {
		if info, oldErr := os.Lstat(filepath.Join(root, "studio", "studio.db")); oldErr == nil {
			if !info.Mode().IsRegular() {
				return nil, errors.New("旧工作区数据库必须为普通文件")
			}
			dir, name = "studio", "studio.db"
		} else if !os.IsNotExist(oldErr) {
			return nil, oldErr
		}
	}
	for _, path := range []string{filepath.Join(root, dir), filepath.Join(root, dir, name)} {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("工作区和数据库不能是符号链接")
		}
	}
	db, e := openDB(filepath.Join(root, dir, name))
	if e != nil {
		return nil, e
	}
	if _, e = db.Exec(schema + ";" + agentSchema); e == nil {
		e = ownerSchema(db)
	}
	if e == nil {
		_, e = db.Exec(indexSchema)
	}
	if e != nil {
		db.Close()
		return nil, e
	}
	ctx, cancel := context.WithCancel(parent)
	// Only turns explicitly marked by this backend can be recovered.
	// A crash may leave the most recent checkpoint without a terminal event.
	if _, e = db.Exec(`UPDATE chat_messages
 SET content_json=CASE WHEN json_valid(content_json) AND content_json LIKE '%"pending":true%' THEN
  (SELECT json_group_array(json(CASE WHEN json_extract(value,'$.type')='tool-call' AND json_extract(value,'$.pending')=1
   THEN json_set(value,'$.pending',json('false'),'$.isError',json('true'),'$.result','调用已中断，授权已失效') ELSE value END)) FROM json_each(content_json))
  ELSE content_json END,
 metadata_json=json_remove(json_set(metadata_json,'$.generationStatus','failed','$.generationSettled',json('true'),'$.incomplete.reason','interrupted'),'$.bqNativePending')
 WHERE metadata_json LIKE '%"bqNativePending":true%' AND json_valid(metadata_json)
 AND json_extract(metadata_json,'$.bqNativePending')=1 AND json_extract(metadata_json,'$.generationSettled')=0`); e != nil {
		cancel()
		db.Close()
		return nil, e
	}
	s := &Service{
		compute:   &computePool{},
		startup:   startupState{helper: make(chan struct{}, 1)},
		transfers: make(chan struct{}, transferWorkers),
		root:      root, dataDir: dir, fetchLatest: func(ctx context.Context) (hostenv.Release, error) {
			dir, src := hostenv.LlamaDir(root, hostenv.Config{})
			if src == "private" && hostenv.LlamaChannel(dir) == hostenv.LlamaOptimized {
				return hostenv.LatestFor(ctx, hostenv.LlamaOptimized)
			}
			return hostenv.Latest(ctx)
		},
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
	if member != nil {
		s.BindMember(member.host, member.id)
		s.OwnerActive = func() bool { return member.host.owner() && member.host.MemberWorkspaceEnabled(member.id) }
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
	for _, init := range []func() error{s.initDesktop, s.initBrowsing, s.initEmbedding, s.initResearch, s.initTraining, s.importLegacy, s.initWorkspace, s.initDatasets, s.initRecipes, s.initMedia, s.initHistoryImport} {
		if err := init(); err != nil {
			s.Close()
			return nil, err
		}
	}
	s.initEngines()
	s.applyDeveloperOptions(obj(s.get(developerKey, nil)))
	s.startIdle()
	if s.member != nil {
		s.member.host.accountsOnline.Store(s.member.id, s)
	}
	return s, nil
}

func (s *Service) ModelState() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.models), s.loading != nil
}

func (s *Service) Busy() bool {
	s.managed.Lock()
	busy := s.managed.cancel != nil
	s.managed.Unlock()
	return busy || s.busyWork()
}
func (s *Service) busyWork() bool {
	s.research.Lock()
	running := len(s.research.running) > 0
	s.research.Unlock()
	s.embedding.Lock()
	indexing := s.embedding.cancel != nil
	s.embedding.Unlock()
	if running || indexing || len(s.embedding.gate) > 0 {
		return true
	}
	if s.trainingBusy() || s.mediaBusy() || s.datasetsBusy() || s.recipesBusy() || s.codeRunning() {
		return true
	}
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
	s.computer.stop(true)
	if s.member != nil {
		s.member.host.accountsOnline.CompareAndDelete(s.member.id, s)
	}
	s.cancel()
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.stopAPI()
	if s.pages.online != nil {
		s.pages.online.Close()
		s.pages.offline.Close()
	}
	s.wg.Wait()
	s.media.api.configure(nil)
	s.settingsMu.Lock()
	s.power.stop()
	s.settingsMu.Unlock()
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

func (s *Service) Handle(w http.ResponseWriter, r *http.Request) bool {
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
	if p == "scheduled-tasks/native-resources" {
		if r.Method != "GET" || !s.owner() {
			fail(w, 403, noAccess)
			return true
		}
		books, e := rows(s.db, "SELECT id,name FROM bq_books WHERE id GLOB 'bqk-*' ORDER BY createdAt DESC")
		if e != nil {
			fail(w, 500, e)
			return true
		}
		servers, e := rows(
			s.db,
			`SELECT id,json_extract(config,'$.display_name') display_name FROM bq_connectors WHERE id GLOB 'bqm-*' ORDER BY rowid`,
		)
		if e != nil {
			fail(w, 500, e)
			return true
		}
		if !s.owner() {
			fail(w, 403, noAccess)
			return true
		}
		respond(w, 200, M{"knowledgeBases": books, "servers": servers})
		return true
	}
	if p == "scheduled-tasks" || strings.HasPrefix(p, "scheduled-tasks/") {
		return s.tasksHTTP(w, r, strings.TrimPrefix(p, "scheduled-tasks"))
	}
	m := M{}
	workspace := nativeWorkspacePath(p) || trainingPath(p) || desktopPath(p)
	if workspace && !s.owner() {
		fail(w, http.StatusForbidden, noAccess)
		return true
	}
	// Uploads are streamed by their handlers.
	if r.Body != nil && r.Body != http.NoBody && r.Method != "GET" && (workspace || sharedJSONRoute(p)) &&
		strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		b, e := io.ReadAll(io.LimitReader(r.Body, (128<<20)+1))
		if e != nil || len(b) > 128<<20 {
			http.Error(w, "请求过大或已中断", 413)
			return true
		}
		r.Body = io.NopCloser(bytes.NewReader(b))
		if len(b) > 0 && (json.Unmarshal(b, &m) != nil || m == nil) {
			if workspace || strings.HasPrefix(p, "rag/") || strings.HasPrefix(p, "mcp/") ||
				strings.HasPrefix(p, "providers/") ||
				ModelTransfer(p) ||
				strings.HasPrefix(p, "inference/") ||
				strings.HasPrefix(p, "/v1/") {
				http.Error(w, "无效 JSON 请求", 400)
				return true
			}
			return false
		}
	}
	if s.member != nil {
		if err := s.memberInput(r, p, m); err != nil {
			fail(w, 403, err)
			return true
		}
	}
	v, e := s.route(w, r, p, m)
	switch e {
	case pass:
		if workspace {
			http.NotFound(w, r)
			return true
		}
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

func sharedJSONRoute(p string) bool {
	for _, prefix := range []string{"account/", "rag/", "mcp/", "providers/", "inference/", "/v1/", "hub/", "chat/", "settings/", "llama/", "picker/", "models/"} {
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

func projectLibraryRoute(p string) bool {
	return p == "chat/projects" || strings.HasPrefix(p, "chat/projects/") || p == "library" ||
		strings.HasPrefix(p, "library/")
}

func nativeWorkspacePath(p string) bool {
	return projectLibraryRoute(p) || mediaRoute(p) || strings.HasPrefix(p, "hub/datasets/") ||
		strings.HasPrefix(p, "data-recipe/")
}

func (s *Service) route(w http.ResponseWriter, r *http.Request, p string, m M) (any, error) {
	switch {
	case strings.HasPrefix(p, "account/"):
		return s.accountModels(r, p, m)
	case trainingPath(p):
		return s.trainingHTTP(w, r, p, m)
	case desktopPath(p):
		return s.desktopHTTP(w, r, p, m)
	case projectLibraryRoute(p):
		return s.workspaceHTTP(w, r, p, m)
	case mediaRoute(p):
		return s.mediaHTTP(w, r, p, m)
	case strings.HasPrefix(p, "hub/datasets/"):
		return s.datasetHTTP(w, r, p, m)
	case strings.HasPrefix(p, "data-recipe/"):
		return s.recipeHTTP(w, r, strings.TrimPrefix(p, "data-recipe/"), m)
	}
	if p == "settings/sandbox" || strings.HasPrefix(p, "settings/sandbox/") {
		return s.sandboxHTTP(r, strings.TrimPrefix(strings.TrimPrefix(p, "settings/sandbox"), "/"), m)
	}
	switch p {
	case "settings/developer":
		return s.developerSettings(r, m)
	case "settings/about":
		return s.about(r, m)
	case "settings/engine-reminders":
		return s.engineReminders(r, m)
	case "settings/startup-compute":
		return s.startupSettings(r, m)
	case "settings/training-environment":
		return s.trainingEnvironment(r, m)
	case "settings/engines":
		return s.managedHTTP(r, m)
	case "settings/default-engine":
		return s.defaultEngineSettings(r, m)
	case "settings/claude-desktop":
		return s.desktopClientAction(r, m)
	case "settings/agent-clients":
		return s.clientSettings(r, m)
	case "settings/native-runtime":
		return s.runtimeSettings(r, m)
	case "system", "system/live", "system/hardware":
		return s.system(p, s.TrainingPID())
	case "health":
		if r.URL.Query().Get("detect_hardware") == "true" {
			return s.trainingHealth(), nil
		}
		source := s.source()
		if source == "modelscope" {
			return M{"status": "ok", "hub_source": "modelscope", "native": true, "modelscope_pages": msPages}, nil
		}
		return M{
			"status":     "ok",
			"hub_source": source,
			"hub_proxy":  "/api/hub/proxy/native",
			"native":     true,
			"mirror":     s.endpoint() != "https://huggingface.co",
		}, nil
	}
	if strings.HasPrefix(p, "rag/") || strings.HasPrefix(p, "mcp/servers/") || p == "settings/web-search" {
		if !s.owner() {
			return nil, errors.New("仅桌面属主可用")
		}
		if strings.HasPrefix(p, "rag/") {
			if tail, ok := strings.CutPrefix(p, "rag/documents/"); ok && (r.Method == "GET" || r.Method == "HEAD") {
				if id, ok := strings.CutSuffix(tail, "/download"); ok {
					doc, e := one(s.db, "SELECT scope FROM bq_documents WHERE id=?", id)
					if e != nil || !strings.HasPrefix(str(doc, "scope"), "knowledge-bases/") {
						return nil, noAccess
					}
					return s.sourceDocument(w, r, str(doc, "scope"), id)
				}
			}
			return s.knowledge(r, strings.TrimPrefix(p, "rag/"), m)
		}
		if strings.HasPrefix(p, "mcp/servers/builtins/") && strings.HasSuffix(p, "/adapter.zip") {
			return s.downloadEditorAdapter(w, r, p)
		}
		return s.connectors(r, p, m)
	}
	switch {
	case strings.HasPrefix(p, "llama/"):
		return s.engine(r, p, m)
	case strings.HasPrefix(p, "settings/"):
		return s.settings(r, p, m)
	case strings.HasPrefix(p, "providers/"):
		return s.providers(r, strings.TrimPrefix(p, "providers/"), m)
	case strings.HasPrefix(p, "chat/"):
		if tail, ok := strings.CutPrefix(p, "chat/threads/"); ok {
			id, action, _ := strings.Cut(tail, "/")
			if action == "edits" || strings.HasPrefix(action, "workdir/") {
				return s.chatDirectory(w, r, id, action, m)
			}
		}
		return s.history(r, p, m)
	case strings.HasPrefix(p, "hub/"), strings.HasPrefix(p, "models/"):
		return s.hub(w, r, p, m)
	case strings.HasPrefix(p, "inference/"), strings.HasPrefix(p, "/v1/"), strings.HasPrefix(p, "picker/"):
		return s.inference(w, r, p, m)
	}
	return nil, pass
}
