package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/gateway"
	"bqtrain/internal/native"
	"bqtrain/internal/studio"
)

var errStudioOff = errors.New("此功能需要 Studio，请先在运行环境启动 Studio")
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
	stopping      bool
	exited        chan struct{}
}

func (a *App) startLocal(ctx context.Context, root string, cfg studio.Config) (*localSession, error) {
	l := &localSession{a: a, ctx: ctx, root: root, cfg: cfg, loginRequired: studio.RequiresLogin(root)}
	n, err := native.New(ctx, root, cfg, a.log)
	if err != nil {
		return nil, err
	}
	l.native = n
	n.OwnerActive = func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		// Starting, authenticating or stopping an optional Studio process
		// does not revoke the original local desktop owner. An authenticated
		// member never acquires owner access through this path.
		desktop := !l.loginRequired && (a.client == nil || a.state.StudioLogin || a.state.ManagedLogin)
		managed := a.state.ManagedLogin && !a.state.StudioLogin && !l.stopping
		return a.local == l && a.state.Phase == "running" && (desktop || managed)
	}
	// Save only this field. Runtime connection drafts, credentials and active
	// processes must survive a path change without a gateway restart.
	n.SaveLlamaDir = func(path string) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.local != l || a.state.Phase != "running" || l.stopping || a.state.StudioLogin || (!a.state.ManagedLogin && (l.loginRequired || a.client != nil)) {
			return errLogin
		}
		cfg := a.state.Config
		cfg.LlamaDir = path
		if err := cfg.Save(root); err != nil {
			return err
		}
		a.state.Config = cfg
		l.cfg.LlamaDir = path
		return nil
	}
	n.ToolClient = func(ctx context.Context) (*studio.Client, error) {
		c, err := a.connected()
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
	n.StartScheduler(func() (bool, string) {
		a.mu.Lock()
		defer a.mu.Unlock()
		active := a.local == l && a.state.Phase == "running"
		owner := a.client != nil && a.state.ManagedLogin && !a.state.StudioLogin && !l.stopping
		if active && owner && a.proc != nil {
			return true, a.proc.TaskWorker
		}
		return active && !l.loginRequired && (a.client == nil || a.state.StudioLogin || a.state.ManagedLogin), ""
	})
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
	if l.stopping {
		if c != nil && !managed && !pendingLogin {
			needsLogin = true
		}
		c = nil
		managed = false
	}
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
	studioMode := c != nil && l.cfg.StudioInference && !native.ModelTransfer(r.URL.Path) && !native.OwnerRoute(r.URL.Path) && !strings.HasPrefix(r.URL.Path, "/api/scheduled-tasks") && r.URL.Path != "/api/system" && r.URL.Path != "/api/system/live" && r.URL.Path != "/api/system/hardware"
	// Starting Studio must not strand the resident model or its in-flight
	// streams, even if compatibility mode is configured.
	if studioMode && (strings.HasPrefix(r.URL.Path, "/api/inference/") || strings.HasPrefix(r.URL.Path, "/v1/")) {
		count, loading := l.native.ModelState()
		studioMode = count == 0 && !loading
	}
	// An existing unowned workspace still requires authentication before
	// opening any owner data. A later Studio login never locks an open desktop.
	monitor := strings.HasPrefix(r.URL.Path, "/api/system")
	if !studioMode && (!needsLogin || managed || monitor) && l.native.Handle(w, r, c, pid) {
		return nil
	}
	if c != nil {
		return c
	}
	if pendingLogin || needsLogin {
		http.Error(w, errLogin.Error(), http.StatusUnauthorized)
	} else if r.URL.Path == "/api/inference/load" && r.Method == http.MethodPost && r.Header.Get("X-BQ-Studio") == "1" {
		// A manual selection may lack catalog metadata. Only this local
		// refusal guarantees the load was never forwarded to an engine.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "model_requires_studio", "detail": "加载此模型需要 Python Studio"})
	} else {
		http.Error(w, errStudioOff.Error(), http.StatusServiceUnavailable)
	}
	return nil
}

// Only this desktop action may launch Python. Neither request headers nor
// background refreshes are authority to start a local process.
func (a *App) StartStudio() error {
	a.mu.Lock()
	l := a.local
	a.mu.Unlock()
	if l == nil {
		return errors.New("请先连接本机网关")
	}
	_, err := l.ensure(a.ctx)
	return err
}

func (a *App) StopStudio() error {
	a.mu.Lock()
	l, proc, c := a.local, a.proc, a.client
	if l == nil || a.state.Phase != "running" {
		a.mu.Unlock()
		return errors.New("当前未连接本地服务")
	}
	if l.pending != nil || l.stopping {
		a.mu.Unlock()
		return errors.New("Studio 正在切换状态")
	}
	if proc == nil {
		a.mu.Unlock()
		return nil
	}
	done, login := l.exited, a.state.StudioLogin
	a.mu.Unlock()
	warning := "停止 Python Studio 会中断正在使用 Studio 的操作、工具调用和定时任务。Go 网关与原生 GGUF、MLX 模型将继续运行。"
	if c != nil && !login {
		warning += serviceWarning(a.ctx, c, true)
	}
	ok, err := a.Confirm(warning, "停止 Studio？")
	if err != nil || !ok {
		return err
	}
	return a.stopManaged(l, proc, done)
}

func (a *App) stopManaged(l *localSession, proc *studio.Process, done chan struct{}) error {
	a.mu.Lock()
	if a.local != l || a.proc != proc || l.stopping {
		a.mu.Unlock()
		return errors.New("Studio 会话已变更")
	}
	l.stopping = true
	a.mu.Unlock()
	closeAdvanced()
	proc.Stop()
	<-done
	return nil
}

func (l *localSession) ensure(request context.Context) (*studio.Client, error) {
	a := l.a
	a.mu.Lock()
	if l.stopping || l.ctx.Err() != nil || a.local != l || a.state.Phase != "running" {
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
	a.mu.Lock()
	cfg := l.cfg
	a.mu.Unlock()
	p, pass, err := studio.Launch(l.root, cfg, a.log)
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
		l.exited = make(chan struct{})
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
	// Stop() and Done() both wait for process exit. Withdraw the reservation
	// before settling, without holding App.mu across the database transaction.
	a.mu.Lock()
	if a.proc == p {
		l.stopping = true
	}
	a.mu.Unlock()
	if err := l.native.StudioExited(p.TaskWorker); err != nil {
		a.log(studio.SafeLine("无法结算 Studio 中断的任务：" + err.Error()))
	}
	a.mu.Lock()
	if a.proc == p {
		close(l.exited)
		l.stopping = false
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
