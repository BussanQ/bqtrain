package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"time"

	"bqtrain/internal/gateway"
	"bqtrain/internal/hostenv"

	wails "github.com/wailsapp/wails/v2/pkg/runtime"
)

type State struct {
	OwnerLocked  bool `json:"ownerLocked"`
	ModelCount   int  `json:"modelCount"`
	ModelLoading bool `json:"modelLoading"`

	Phase           string         `json:"phase"`
	Error           string         `json:"error"`
	Base            string         `json:"base"`
	Home            string         `json:"home"`
	Python          string         `json:"python"`
	Candidates      []string       `json:"candidates"`
	PID             int            `json:"pid"`
	Started         int64          `json:"started"`
	Config          hostenv.Config `json:"config"`
	Platform        string         `json:"platform"`
	CanInstall      bool           `json:"canInstall"`
	LlamaDir        string         `json:"llamaDir"`
	LlamaSource     string         `json:"llamaSource"`
	CanInstallLlama bool           `json:"canInstallLlama"`
}

type App struct {
	ctx           context.Context
	mu            sync.Mutex
	closing       sync.Mutex
	state         State
	logs          []string
	gate          *gateway.Gateway
	local         *localSession
	cancel        context.CancelFunc
	finished      chan struct{}
	ready         bool
	pendingPage   string
	pendingParams map[string]string
}

func newApp(root string) *App {
	cfg, err := hostenv.Load(root)
	a := &App{state: State{Phase: "stopped", Home: root, Config: cfg, Platform: runtime.GOOS}}
	if err != nil {
		a.state.Phase = "error"
		a.state.Error = err.Error()
	}
	return a
}
func (a *App) startup(ctx context.Context) {
	a.mu.Lock()
	a.ctx = ctx
	a.mu.Unlock()
	if s := a.State(); s.Phase == "stopped" {
		_ = a.Start()
	}
}
func (a *App) shutdown(_ context.Context) { a.SetMenuBar(false); _ = a.Stop() }
func (a *App) beforeClose(ctx context.Context) bool {
	if !a.closing.TryLock() {
		return true
	}
	defer a.closing.Unlock()
	s := a.State()
	if s.Phase == "installing" {
		ok, _ := a.Confirm("正在安装运行组件。退出会取消本次安装。", "退出 BQTrain？")
		return !ok
	}
	if s.Phase != "running" {
		return false
	}
	a.mu.Lock()
	l := a.local
	a.mu.Unlock()
	message := ""
	if l != nil && l.native.Busy() {
		message = "退出会中断正在进行的本机任务。训练、导出尚未写入的进度可能丢失。"
	}
	if message != "" {
		ok, _ := a.Confirm(message, "退出 BQTrain？")
		return !ok
	}
	return false
}
func (a *App) State() State {
	a.mu.Lock()
	s := a.state
	local := a.local
	if local != nil {
		s.OwnerLocked = local.ownerLocked
	}
	a.mu.Unlock()
	if local != nil {
		s.ModelCount, s.ModelLoading = local.native.ModelState()
		s.PID = local.native.TrainingPID()
	}
	s.CanInstall = hostenv.CanInstall()
	s.CanInstallLlama = hostenv.CanInstallLlama(s.Home)
	s.LlamaDir, s.LlamaSource = hostenv.LlamaDir(s.Home, s.Config)
	s.Candidates = hostenv.Candidates(s.Home)
	s.Python = hostenv.Interpreter(s.Home, s.Config)
	return s
}
func (a *App) Logs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string{}, a.logs...)
}
func (a *App) log(line string) {
	if strings.Contains(line, `"request_completed"`) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.logs) >= 400 {
		a.logs = append([]string{}, a.logs[100:]...)
	}
	a.logs = append(a.logs, time.Now().Format("15:04:05")+"  "+line)
}

func normalize(c hostenv.Config) hostenv.Config {
	c.Python = strings.TrimSpace(c.Python)
	c.CacheDir = strings.TrimSpace(c.CacheDir)
	c.LlamaDir = strings.TrimSpace(c.LlamaDir)
	return c
}

func (a *App) ValidateConfig(c hostenv.Config) error {
	a.mu.Lock()
	previous := a.state.Config
	a.mu.Unlock()
	return normalize(c).ValidateChange(previous)
}

func (a *App) Configure(c hostenv.Config) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return errors.New("请先停止当前运行环境")
	}
	c = normalize(c)
	if err := c.Save(a.state.Home); err != nil {
		return err
	}
	a.state.Config = c
	a.state.Error = ""
	a.state.Phase = "stopped"
	return nil
}

func (a *App) Install(component string, cfg hostenv.Config) error {
	cfg = normalize(cfg)
	switch component {
	case "training":
		cfg.Python = ""
	case "llama":
		cfg.LlamaDir = ""
	default:
		return errors.New("未知的运行组件")
	}
	return a.begin(component, cfg)
}

func (a *App) Start() error { return a.begin("", hostenv.Config{}) }
func (a *App) begin(component string, cfg hostenv.Config) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		return errors.New("运行环境已启动")
	}
	if component == "" {
		cfg = a.state.Config
	}
	if err := cfg.ValidateRuntime(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(a.ctx)
	a.cancel = cancel
	a.state.Phase = "starting"
	if component != "" {
		a.state.Phase = "installing"
	}
	a.state.Error = ""
	a.logs = nil
	a.finished = make(chan struct{})
	go a.manage(ctx, component, cfg, a.state.Home)
	return nil
}

func (a *App) manage(ctx context.Context, component string, cfg hostenv.Config, root string) {
	var err error
	var local *localSession
	defer func() {
		a.mu.Lock()
		gate := a.gate
		a.gate = nil
		a.state.Base = ""
		a.mu.Unlock()
		if gate != nil {
			gate.Close()
		}
		if local != nil {
			local.close()
		}
		if err != nil && ctx.Err() == nil {
			a.log(hostenv.SafeLine(err.Error()))
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.state.Started = 0
		a.state.PID = 0
		a.local = nil
		a.state.Phase = "stopped"
		if err != nil && ctx.Err() == nil {
			a.state.Phase = "error"
			a.state.Error = err.Error()
		}
		a.cancel()
		a.cancel = nil
		close(a.finished)
	}()
	if component != "" {
		if component == "llama" {
			if err = hostenv.InstallLlama(ctx, root, cfg, a.log); err != nil || ctx.Err() != nil {
				return
			}
		} else {
			if err = hostenv.Install(ctx, root, a.log); err != nil || ctx.Err() != nil {
				return
			}
			cfg.Python = hostenv.InstalledPython(root)
			if cfg.Python == "" {
				err = errors.New("未找到刚安装的 Python 环境，请从运行环境中重新选择")
				return
			}
		}
		if err = cfg.Save(root); err != nil {
			return
		}
		a.mu.Lock()
		a.state.Config = cfg
		a.state.Phase = "starting"
		a.mu.Unlock()
	}
	local, err = a.startLocal(ctx, root, cfg)
	if err == nil {
		<-ctx.Done()
	}
}
func (a *App) Stop() error {
	a.mu.Lock()
	if a.cancel == nil {
		a.mu.Unlock()
		return nil
	}
	done := a.finished
	a.state.Phase = "stopping"
	a.cancel()
	a.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-time.After(25 * time.Second):
		return fmt.Errorf("停止超时，请检查 %s", a.state.Home)
	}
}
func (a *App) EncryptCredential(value string) (string, error) {
	a.mu.Lock()
	l := a.local
	a.mu.Unlock()
	if l == nil || !l.native.OwnerActive() {
		return "", errWorkspaceOwner
	}
	return l.native.EncryptCredential(value)
}
func showMain(ctx context.Context) {
	if ctx == nil {
		return
	}
	if runtime.GOOS == "darwin" {
		wails.Show(ctx)
	}
	wails.WindowUnminimise(ctx)
	wails.WindowShow(ctx)
}

func (a *App) navigate(page string, params map[string]string) {
	a.mu.Lock()
	ctx := a.ctx
	if !a.ready || ctx == nil {
		a.pendingPage, a.pendingParams = page, params
		a.mu.Unlock()
		return
	}
	a.mu.Unlock()
	showMain(ctx)
	wails.EventsEmit(ctx, "navigate", page, params)
}

// A URL may arrive before the web view has subscribed to navigation events.
func (a *App) NavigationReady() {
	a.mu.Lock()
	a.ready = true
	page, params := a.pendingPage, a.pendingParams
	a.pendingPage, a.pendingParams = "", nil
	a.mu.Unlock()
	if page != "" {
		a.navigate(page, params)
	}
}
