package native

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"bqtrain/internal/desktopprofile"
)

// The temporary desktop listener has one privilege, Messages inference
// against the selected resident. It is independent of the public API and
// has no endpoint for tool execution or workspace changes.
type desktopClientState struct {
	sync.Mutex
	app         desktopprofile.Application
	active      *desktopGateway
	lastMessage string
}
type desktopGateway struct {
	http   *http.Server
	model  *server
	id     string
	cancel context.CancelFunc
}

func (s *Service) residentClient(id string) *server {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.models {
		if !m.stopping && m.publicID() == id {
			return m
		}
	}
	return nil
}
func (s *Service) openDesktopGateway(app desktopprofile.Application, state desktopprofile.State, model *server) error {
	id := model.publicID()
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return e
	}
	key := "bqd-" + randomID()
	sum := sha256.Sum256([]byte("Bearer " + key))
	ctx, stop := context.WithCancel(s.ctx)
	srv := &http.Server{
		Addr:              listener.Addr().String(),
		ReadHeaderTimeout: 6 * time.Second,
		ReadTimeout:       1 * time.Minute,
		WriteTimeout:      31 * time.Minute,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    16 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}
	conn := &desktopGateway{http: srv, model: model, id: id, cancel: stop}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != srv.Addr || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" ||
			ctx.Err() != nil ||
			!s.owner() ||
			s.residentClient(id) != model {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path != "/v1/models" && r.URL.Path != messagePath && r.URL.Path != countPath {
			http.NotFound(w, r)
			return
		}
		digest, ok := apiCredential(r)
		if !ok || subtle.ConstantTimeCompare(digest[:], sum[:]) != 1 {
			apiError(w, 401, "invalid_api_key", "Unauthorized")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		s.mu.Lock()
		if s.closing || ctx.Err() != nil {
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		s.wg.Add(1)
		s.mu.Unlock()
		defer s.wg.Done()
		s.serveAPI(w, r, apiGrant{key: []string{id}, resident: model})
	})
	if e = desktopprofile.Link(app.Directory(), state.Revision, "http://"+srv.Addr, key, id); e != nil {
		listener.Close()
		stop()
		return e
	}
	s.desktopClient.active = conn
	s.desktopClient.lastMessage = ""
	s.wg.Go(func() { defer stop(); _ = srv.Serve(listener) })
	s.wg.Go(func() {
		defer s.finishDesktopGateway(conn)
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		// A slow app launch must not be mistaken for exit.
		expires := time.Now().Add(2 * time.Minute)
		seen := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !s.owner() || s.residentClient(id) != model {
					return
				}
				running, e := app.Running(ctx)
				if e == nil && running {
					seen = true
				}
				if e == nil && !running && (seen || time.Now().After(expires)) {
					return
				}
			}
		}
	})
	return nil
}
func (s *Service) finishDesktopGateway(conn *desktopGateway) {
	state := &s.desktopClient
	state.Lock()
	defer state.Unlock()
	if state.active == conn {
		_ = s.releaseDesktopGateway()
	}
}
func (s *Service) releaseDesktopGateway() error {
	d := &s.desktopClient
	if v := d.active; v != nil {
		v.cancel()
		_ = v.http.Close()
		d.active = nil
	}
	if e := desktopprofile.Restore(d.app.Directory(), ""); e != nil {
		d.lastMessage = e.Error()
		return e
	}
	d.lastMessage = ""
	return nil
}

func (s *Service) desktopClientAction(r *http.Request, m M) (M, error) {
	if s.member != nil || !s.owner() || location(r.Context()).Remote {
		return nil, noAccess
	}
	d := &s.desktopClient
	d.Lock()
	defer d.Unlock()
	if d.app == nil {
		app, e := desktopprofile.Discover()
		if e != nil {
			return nil, e
		}
		d.app = app
	}
	app := d.app
	state, e := desktopprofile.Inspect(app.Directory())
	if e != nil {
		return nil, e
	}
	running, e := app.Running(r.Context())
	if e != nil {
		return nil, e
	}
	if r.Method == "GET" {
		result := M{
			"installed": app.Installed(),
			"running":   running,
			"active":    d.active != nil && state.Linked,
			"pending":   state.Pending,
			"revision":  state.Revision,
			"message":   d.lastMessage,
		}
		if d.active != nil {
			result["model_id"] = d.active.id
		}
		return result, nil
	}
	if r.Method != "POST" || m["confirmed"] != true || state.Revision != str(m, "revision") || m["running"] != running {
		return nil, desktopprofile.ErrChange
	}
	action := str(m, "action")
	if action != "connect" && action != "open" && action != "disconnect" {
		return nil, noAccess
	}
	if action == "connect" && (state.Pending || d.active != nil) {
		return nil, errors.New("请先恢复上次连接")
	}
	if action == "open" && (!state.Linked || d.active == nil) {
		return nil, errors.New("请先连接当前模型")
	}
	if action != "disconnect" && !app.Installed() {
		return nil, errors.New("未检测到 Claude Desktop")
	}
	model := s.residentClient(str(m, "model_id"))
	if action == "connect" && (model == nil || model.pid != num(m, "pid")) {
		return nil, errors.New("模型已卸载或重载，请重新选择")
	}
	if action == "disconnect" && !state.Pending && d.active == nil {
		return nil, noAccess
	}
	if running && action != "open" {
		if m["confirm_quit"] != true {
			return nil, errors.New("请先保存工作并确认退出 Claude Desktop")
		}
		if e = app.Quit(r.Context()); e != nil {
			return nil, e
		}
	}
	if !s.owner() || r.Context().Err() != nil {
		return nil, noAccess
	}
	switch action {
	case "disconnect":
		if d.active != nil {
			e = s.releaseDesktopGateway()
		} else {
			e = desktopprofile.Restore(app.Directory(), state.Revision)
		}
		if e != nil {
			return nil, e
		}
		d.lastMessage = ""
		return M{"active": false}, nil
	case "connect":
		if s.residentClient(str(m, "model_id")) != model {
			return nil, desktopprofile.ErrChange
		}
		if e = s.openDesktopGateway(app, state, model); e != nil {
			return nil, e
		}
	}
	op, stop := context.WithTimeout(r.Context(), 20*time.Second)
	defer stop()
	if e = app.Open(op); e != nil {
		if action == "connect" {
			if restoreErr := s.releaseDesktopGateway(); restoreErr != nil {
				return nil, restoreErr
			}
		}
		return nil, errors.New("未能打开 Claude Desktop，请检查应用安装和权限")
	}
	return M{"active": true}, nil
}
