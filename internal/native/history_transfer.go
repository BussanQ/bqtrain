package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/transfer"
)

// Import mappings deliberately survive local deletes. An unattended sync must
// never restore a thread, project or message that its owner has removed.
func (s *Service) initHistoryImport() error {
	_, err := s.db.Exec(`
 CREATE TABLE IF NOT EXISTS bq_import_sources(
 id TEXT PRIMARY KEY,config_json TEXT NOT NULL,enabled INTEGER NOT NULL,last INTEGER NOT NULL,
 summary_json TEXT NOT NULL,error TEXT NOT NULL DEFAULT '');
 CREATE TABLE IF NOT EXISTS bq_import_map(
 scope TEXT NOT NULL,kind TEXT NOT NULL,original TEXT NOT NULL,target TEXT NOT NULL,revision TEXT NOT NULL,
 PRIMARY KEY(scope,kind,original));
 CREATE TABLE IF NOT EXISTS bq_import_messages(
 scope TEXT NOT NULL,thread TEXT NOT NULL,original TEXT NOT NULL,local TEXT NOT NULL,stamp TEXT NOT NULL,
 PRIMARY KEY(scope,thread,original));`)
	return err
}

type historyImports struct {
	sync.Mutex
	cancel  context.CancelFunc
	running string
}

type historyPlan struct {
	Source         string   `json:"source"`
	Directory      string   `json:"directory"`
	Identity       string   `json:"identity"`
	All            bool     `json:"all"`
	Groups         []string `json:"groups"`
	Threads        []string `json:"threads"`
	CreateProjects bool     `json:"create_projects"`
	Excluded       []string `json:"excluded"`
	Minutes        int      `json:"minutes"`
}

func (p historyPlan) id() string { return transfer.ID(p.Source, p.Directory) }
func (p historyPlan) selection() func(string, string) bool {
	threads, groups := map[string]bool{}, map[string]bool{}
	for _, id := range p.Threads {
		threads[id] = true
	}
	for _, id := range p.Groups {
		groups[id] = true
	}
	excluded := map[string]bool{}
	for _, group := range p.Excluded {
		excluded[group] = true
	}
	return func(id, group string) bool { return p.All && !excluded[group] || threads[id] || groups[group] }
}

type historyRequest struct {
	historyPlan
	Revision            string   `json:"revision"`
	ReviewConnectors    bool     `json:"review_connectors"`
	Connectors          []string `json:"connectors"`
	Instructions        bool     `json:"instructions"`
	ProjectInstructions bool     `json:"project_instructions"`
	Restore             bool     `json:"restore"`
	Sync                bool     `json:"sync"`
}

type historyReview struct {
	*transfer.Index
	servers  map[string]importedServer
	previews []M
	revision string
}

var changedImport = errors.New("来源或配置已变更，请重新扫描后再确认")
var busyImport = errors.New("已有导入或同步正在进行")
var unknownImport = errors.New("找不到这项自动同步，请刷新列表")

func (s *Service) historyImportsHTTP(r *http.Request, path string, m M) (any, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote || r.Context().Value(limitedRemoteKey{}) == true {
		return nil, noAccess
	}
	h := &s.imports
	if path == "" && r.Method == "GET" {
		h.Lock()
		running := h.running
		h.Unlock()
		plans, e := rows(
			s.db,
			`SELECT id,config_json,enabled AS is_enabled,last,summary_json,error FROM bq_import_sources ORDER BY last DESC`,
		)
		if e != nil {
			return nil, e
		}
		for _, p := range plans {
			delete(obj(p["config"]), "identity")
		}
		return M{"sources": transfer.Sources, "plans": plans, "running": running, "connectors": s.cfg.Tools}, nil
	}
	if m["confirmed"] != true {
		return nil, noAccess
	}
	if path == "/cancel" && r.Method == "POST" {
		h.Lock()
		defer h.Unlock()
		if h.cancel != nil {
			h.cancel()
		}
		return M{"ok": true}, nil
	}
	ctx, done, err := s.startHistoryTask(r.Context(), path)
	if err != nil {
		return nil, err
	}
	defer done()
	id := str(m, "id")
	switch {
	case r.Method == "POST" && path == "/detect":
		home, e := os.UserHomeDir()
		if e != nil {
			return nil, e
		}
		available := []string{}
		for _, source := range transfer.Sources {
			for _, dir := range source.Locations(home) {
				if info, e := os.Lstat(dir); e == nil && info.IsDir() {
					available = append(available, source.Key)
					break
				}
			}
		}
		return M{"available": available}, nil
	case r.Method == "POST" && (path == "/preview" || path == "/apply"):
		var req historyRequest
		if json.Unmarshal([]byte(encode(m)), &req) != nil || len(req.Directory) > 8192 ||
			len(req.Threads) > transfer.MaxSessions ||
			len(req.Groups) > transfer.MaxSessions ||
			len(req.Excluded) > transfer.MaxSessions+1 ||
			len(req.Connectors) > 256 {
			return nil, errors.New("导入选项无效")
		}
		req.Identity = ""
		preview := path == "/preview"
		if !preview && req.Revision == "" {
			return nil, changedImport
		}
		if req.Minutes == 0 {
			req.Minutes = 15
		}
		for _, v := range [][]string{req.Threads, req.Groups, req.Excluded} {
			for _, id := range v {
				if id != "" && len(id) != 32 {
					return nil, changedImport
				}
			}
		}
		if !slices.Contains([]int{5, 15, 30, 60, 360, 1440}, req.Minutes) {
			return nil, errors.New("请选择同步间隔")
		}
		if (req.ReviewConnectors || len(req.Connectors) > 0) && !s.cfg.Tools {
			return nil, noAccess
		}
		review, err := s.reviewHistory(ctx, &req, preview, false)
		if err != nil {
			return nil, err
		}
		if preview {
			memory := obj(s.get("bq_chat-memory", nil))
			for _, server := range review.previews {
				var exists bool
				if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM bq_connectors WHERE lower(json_extract(config,'$.display_name'))=lower(?))`, server["name"]).Scan(&exists); err != nil {
					return nil, err
				}
				server["exists"] = exists
			}
			return M{"index": review.Index, "revision": review.revision, "connectors": review.previews,
				"has_instructions": review.Instructions != "" &&
					strings.Contains(str(memory, "text"), review.Instructions),
				"memory_external": memory["enabled"] == true && memory["share_external"] == true}, nil
		}
		if req.Revision != review.revision {
			return nil, changedImport
		}
		return s.saveHistory(ctx, &req, review, false)
	case path == "/sync" && r.Method == "POST":
		return s.refreshHistory(ctx, id, false, false)
	case path == "" && r.Method == "PUT":
		state, ok := m["enabled"].(bool)
		if !ok {
			return nil, noAccess
		}
		res, e := s.db.ExecContext(ctx, "UPDATE bq_import_sources SET enabled=? WHERE id=?", state, id)
		return importUpdated(res, e)
	case path == "" && r.Method == "DELETE":
		res, e := s.db.ExecContext(ctx, "DELETE FROM bq_import_sources WHERE id=?", id)
		return importUpdated(res, e)
	}
	return nil, pass
}

func importUpdated(res sql.Result, e error) (M, error) {
	if e != nil {
		return nil, e
	}
	if n, e := res.RowsAffected(); e != nil || n != 1 {
		return nil, unknownImport
	}
	return M{"ok": true}, nil
}

func (s *Service) startHistoryTask(parent context.Context, label string) (context.Context, func(), error) {
	h := &s.imports
	h.Lock()
	defer h.Unlock()
	if h.cancel != nil {
		return nil, nil, busyImport
	}
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(s.ctx, cancel)
	h.running = label
	h.cancel = cancel
	return ctx, func() {
		stop()
		cancel()
		h.Lock()
		h.cancel = nil
		h.running = ""
		h.Unlock()
	}, nil
}

func (s *Service) reviewHistory(
	ctx context.Context,
	req *historyRequest,
	preview, automatic bool,
) (*historyReview, error) {
	view := &historyReview{previews: []M{}, servers: map[string]importedServer{}}
	selection := transfer.Selection{SkipInstructions: automatic}
	selection.Check = func(root *os.Root) error {
		identity, err := rootIdentity(root)
		if err != nil || identity == "" || req.Identity != "" && identity != req.Identity {
			return errors.New("导入目录已更换，请重新选择并核对来源")
		}
		if req.Source == "legacy" {
			db := "bqtrain.db"
			if s.dataDir == "studio" {
				db = "studio.db"
			}
			local, e := os.Stat(filepath.Join(s.root, s.dataDir, db))
			if e != nil {
				return e
			}
			for _, name := range []string{"studio.db", "bqtrain.db", filepath.Join("workspace", "bqtrain.db")} {
				if source, e := root.Stat(name); e == nil && os.SameFile(local, source) {
					return errors.New("不能将正在使用的工作区作为备份来源")
				}
			}
		}
		req.Identity = identity
		return ctx.Err()
	}
	if !preview {
		selectThread := req.selection()
		seen := map[string]string{}
		if automatic {
			data, err := rows(
				s.db,
				`SELECT original,revision FROM bq_import_map WHERE scope=? AND kind='thread'`,
				req.id(),
			)
			if err != nil {
				return nil, err
			}
			for _, r := range data {
				seen[str(r, "original")] = str(r, "revision")
			}
		}
		selection.Include = func(id, group, rev string) bool { return selectThread(id, group) && seen[id] != rev }
	}
	defaults := req.Directory == ""
	idx, err := transfer.Review(ctx, req.Source, req.Directory, selection)
	if err != nil {
		return nil, err
	}
	view.Index = idx
	req.Directory = idx.Root
	revisions := []string{idx.Revision, req.Identity}
	if !automatic && req.ReviewConnectors && idx.Source.Connectors {
		for _, file := range localMCPConfigs() {
			source := file.key
			if source == "claude-code" {
				source = "claude"
			}
			if source == "opencode-jsonc" {
				source = "opencode"
			}
			if source != req.Source {
				continue
			}
			// A backup is self-contained. Never fall back to the signed-in user's
			// live configuration when a backup directory was explicitly selected.
			if !defaults || source != "claude" && source != "opencode" {
				file.path = filepath.Join(idx.Root, filepath.Base(file.path))
			}
			cfg, rev, e := file.read()
			if errors.Is(e, fs.ErrNotExist) {
				continue
			}
			revisions = append(revisions, file.key, rev)
			if e != nil {
				idx.Warnings = append(idx.Warnings, "无法解析 "+filepath.Base(file.path))
				continue
			}
			if cfg["mcpServers"] == nil && cfg["mcp_servers"] == nil && cfg["mcp"] == nil && cfg["servers"] == nil {
				continue
			}
			servers, issues := importedServers(cfg)
			for _, problem := range issues {
				idx.Warnings = append(idx.Warnings, str(problem, "message"))
			}
			for _, server := range servers {
				key := transfer.ID(file.key, server.name)
				item := server.preview()
				item["id"] = key
				item["file"] = filepath.Base(file.path)
				view.previews = append(view.previews, item)
				view.servers[key] = server
			}
		}
	}
	view.revision = transfer.ID(revisions...)
	if !s.owner() {
		return nil, noAccess
	}
	return view, ctx.Err()
}

// Automatic jobs only have a pinned directory, thread selection and cadence.
// They do not retain connector secrets, instructions or one-time confirmations.
func (s *Service) syncHistories() {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	startup := time.NewTimer(time.Second)
	defer startup.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-startup.C:
			s.syncAvailableHistories(true)
		case <-ticker.C:
			if s.owner() {
				s.cleanupSideChats(s.ctx)
			}
			s.syncAvailableHistories(false)
		}
	}
}
func (s *Service) syncAvailableHistories(startup bool) {
	if !s.owner() || s.member != nil {
		return
	}
	plans, err := rows(
		s.db,
		`SELECT id FROM bq_import_sources WHERE enabled=1 AND (? OR last+60000*json_extract(config_json,'$.minutes')<=?) ORDER BY last`,
		startup,
		now(),
	)
	if err != nil {
		return
	}
	for _, plan := range plans {
		if !s.owner() {
			return
		}
		id := str(plan, "id")
		ctx, done, e := s.startHistoryTask(s.ctx, id)
		if e != nil {
			return
		}
		_, _ = s.refreshHistory(ctx, id, true, startup)
		done()
	}
}

func (s *Service) refreshHistory(ctx context.Context, id string, due, startup bool) (M, error) {
	var raw string
	var enabled bool
	var last int64
	if e := s.db.QueryRowContext(ctx, "SELECT config_json,enabled,last FROM bq_import_sources WHERE id=?", id).Scan(&raw, &enabled, &last); e != nil {
		return nil, unknownImport
	}
	var req historyRequest
	if json.Unmarshal([]byte(raw), &req.historyPlan) != nil || req.Identity == "" || req.Directory == "" ||
		req.id() != id ||
		req.Minutes < 5 {
		return nil, unknownImport
	}
	if due && (!enabled || !startup && last+int64(req.Minutes)*60000 > now()) {
		return nil, nil
	}
	view, e := s.reviewHistory(ctx, &req, false, true)
	var result M
	if e == nil {
		result, e = s.saveHistory(ctx, &req, view, true)
	}
	if e != nil && s.owner() {
		msg := strings.TrimSpace(e.Error())
		if errors.Is(ctx.Err(), context.Canceled) {
			msg = "同步已取消"
		}
		_, _ = s.db.Exec("UPDATE bq_import_sources SET last=?,error=? WHERE id=?", now(), transfer.Short(msg, 512), id)
	}
	return result, e
}
