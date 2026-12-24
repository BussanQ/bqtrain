package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/gateway"
	"bqtrain/internal/native"
	"bqtrain/internal/studio"
)

var errLogin = errors.New("请在运行环境登录本地 Studio 或完成密码重设")

type attempt struct {
	done   chan struct{}
	client *studio.Client
	err    error
}

type localSession struct {
	a             *App
	ctx           context.Context
	root          string
	cfg           studio.Config
	native        *native.Service
	loginRequired bool
	pending       *attempt // protected by App.mu
	workers       sync.WaitGroup
}

func (a *App) startLocal(ctx context.Context, root string, cfg studio.Config) (*localSession, error) {
	l := &localSession{a: a, ctx: ctx, root: root, cfg: cfg, loginRequired: studio.RequiresLogin(root)}
	n, err := native.New(ctx, root, cfg, a.log)
	if err != nil {
		return nil, err
	}
	l.native = n
	n.ToolClient = func(ctx context.Context) (*studio.Client, error) {
		c, err := l.ensure(ctx)
		if err != nil {
			return nil, err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.local != l || a.client != c || !a.state.ManagedLogin || a.state.StudioLogin {
			return nil, errLogin
		}
		return c, nil
	}
	gate, err := gateway.OpenLocal(l.route)
	if err != nil {
		n.Close()
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() == nil {
		a.local = l
		a.gate = gate
		a.state.Base = gate.Base
		a.state.Phase = "running"
		a.state.Started = time.Now().Unix()
	} else {
		gate.Close()
	}
	return l, nil
}

func (l *localSession) route(w http.ResponseWriter, r *http.Request) *studio.Client {
	a := l.a
	a.mu.Lock()
	c, p, phase, managed, needsLogin := a.client, a.proc, a.state.Phase, a.state.ManagedLogin, l.loginRequired
	pendingLogin := a.state.StudioLogin
	if pendingLogin {
		c = nil
		managed = false
	}
	a.mu.Unlock()
	if phase != "running" {
		http.Error(w, "运行环境不可用", 503)
		return nil
	}
	if c != nil && !managed {
		return c
	}

	pid := 0
	if p != nil {
		pid = p.PID
	}
	// Explicit compatibility mode lets Studio own its complete inference stack.
	// Cold background checks still cannot trigger Python.
	studioMode := l.cfg.StudioInference && r.URL.Path != "/api/system" && r.URL.Path != "/api/system/live" && r.URL.Path != "/api/system/hardware"
	// An existing unowned workspace still requires authentication before
	// opening any owner data. A later Studio login never locks an open desktop.
	monitor := strings.HasPrefix(r.URL.Path, "/api/system")
	if !studioMode && (!needsLogin || managed || monitor) && l.native.Handle(w, r, c, pid) {
		return nil
	}
	if c != nil {
		return c
	}
	path := r.URL.Path
	// A status poll, stale model id or unknown route may never boot Python.
	explicit := r.Header.Get("X-BQ-Studio") == "1"
	if studioMode && !strings.HasSuffix(path, "/status") && path != "/api/scheduled-tasks/runs" && path != "/api/hub/active-downloads" {
		explicit = true
	}
	for _, prefix := range []string{"/api/train/", "/api/export/", "/api/hub/datasets/", "/api/data-recipe/", "/api/hub/modelscope/"} {
		if strings.HasPrefix(path, prefix) && !strings.HasSuffix(path, "/status") && !strings.HasSuffix(path, "/active-downloads") {
			explicit = true
		}
	}
	if pendingLogin || needsLogin && !explicit {
		http.Error(w, errLogin.Error(), http.StatusUnauthorized)
		return nil
	}
	if !explicit {
		http.Error(w, "此功能需要 Studio，请在运行环境启动 Studio", 503)
		return nil
	}
	c, err := l.ensure(r.Context())
	if err != nil {
		status := 503
		if errors.Is(err, errLogin) {
			status = 401
		}
		http.Error(w, err.Error(), status)
		return nil
	}
	return c
}

func (a *App) StartStudio() error { _, e := a.connected(); return e }

func (l *localSession) ensure(request context.Context) (*studio.Client, error) {
	a := l.a
	a.mu.Lock()
	if l.ctx.Err() != nil || a.local != l || a.state.Phase != "running" {
		a.mu.Unlock()
		return nil, errors.New("会话不可用，请检查运行环境")
	}
	if a.state.StudioLogin {
		a.mu.Unlock()
		return nil, errLogin
	}
	if a.client != nil {
		c := a.client
		a.mu.Unlock()
		return c, nil
	}
	op := l.pending
	if op == nil {
		op = &attempt{done: make(chan struct{})}
		l.pending = op
		l.workers.Add(1)
		go l.launch(op)
	}
	a.mu.Unlock()
	select {
	case <-op.done:
		return op.client, op.err
	case <-request.Done():
		return nil, request.Err()
	case <-l.ctx.Done():
		return nil, l.ctx.Err()
	}
}

func (l *localSession) launch(op *attempt) {
	defer l.workers.Done()
	a := l.a
	a.log("正在按需启动 Studio")
	p, pass, err := studio.Launch(l.root, l.cfg, a.log)
	var c *studio.Client
	if err == nil {
		ctx, cancel := context.WithTimeout(l.ctx, 4*time.Minute)
		var origin string
		origin, err = p.WaitReady(ctx)
		if err == nil {
			c, err = studio.NewClient(origin)
		}
		if err == nil && pass != "" {
			err = c.Login(ctx, "unsloth", pass)
		}
		cancel()
	}
	if c != nil && err != nil && !errors.Is(err, studio.ErrCredentials) && !errors.Is(err, studio.ErrChangeRequired) {
		c.Close()
		c = nil
		err = errors.Join(errors.New("Studio 暂时不可用，请重试"), err)
	}
	if c == nil && p != nil {
		p.Stop()
	}
	a.mu.Lock()
	l.pending = nil
	if l.ctx.Err() != nil {
		err = l.ctx.Err()
	} else if c != nil {
		a.proc = p
		a.client = c
		a.state.PID = p.PID
		a.state.Origin = c.Origin
		a.state.PasswordRequired = errors.Is(err, studio.ErrChangeRequired)
		a.state.ManagedLogin = pass != "" && (err == nil || a.state.PasswordRequired)
		if pass == "" || err != nil {
			a.state.StudioLogin = true
			err = errLogin
		}
	}
	if err == nil {
		op.client = c
	}
	op.err = err
	close(op.done)
	a.mu.Unlock()
	if err != nil {
		a.log(studio.SafeLine(err.Error()))
	}
	if c == nil {
		return
	}
	select {
	case <-l.ctx.Done():
		p.Stop()
	case <-p.Done():
		a.log(studio.SafeLine(p.ExitError().Error()))
	}
	c.Close()
	a.mu.Lock()
	if a.proc == p {
		a.client = nil
		a.proc = nil
		a.state.PID = 0
		a.state.Origin = ""
		a.state.PasswordRequired = false
		a.state.ManagedLogin = false
		a.state.StudioLogin = false
	}
	a.mu.Unlock()
}

func (l *localSession) close() { l.workers.Wait(); l.native.Close() }
