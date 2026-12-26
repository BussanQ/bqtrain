package main

import (
	"bqtrain/internal/gateway"
	"bqtrain/internal/studio"
	"context"
	"errors"
	"fmt"
	wails "github.com/wailsapp/wails/v2/pkg/runtime"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type State struct {
	StudioStarting bool `json:"studioStarting"`
	StudioStopping bool `json:"studioStopping"`
	OwnerLocked    bool `json:"ownerLocked"`
	ModelCount     int  `json:"modelCount"`
	ModelLoading   bool `json:"modelLoading"`

	StudioLogin      bool          `json:"studioLogin,omitempty"`
	PasswordRequired bool          `json:"passwordRequired"`
	ManagedLogin     bool          `json:"managedLogin"`
	Phase            string        `json:"phase"`
	Error            string        `json:"error"`
	Base             string        `json:"base"`
	Origin           string        `json:"origin"`
	Home             string        `json:"home"`
	Python           string        `json:"python"`
	Candidates       []string      `json:"candidates"`
	PID              int           `json:"pid"`
	Started          int64         `json:"started"`
	Config           studio.Config `json:"config"`
	Platform         string        `json:"platform"`
	CanInstall       bool          `json:"canInstall"`
	LlamaDir         string        `json:"llamaDir"`
	LlamaSource      string        `json:"llamaSource"`
	CanInstallLlama  bool          `json:"canInstallLlama"`
}

type App struct {
	ctx           context.Context
	mu            sync.Mutex
	closing       sync.Mutex
	state         State
	logs          []string
	client        *studio.Client
	gate          *gateway.Gateway
	proc          *studio.Process
	local         *localSession
	cancel        context.CancelFunc
	finished      chan struct{}
	ready         bool
	pendingPage   string
	pendingParams map[string]string
}

func newApp(root string) *App {
	cfg, err := studio.Load(root)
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
	if s := a.State(); (s.Config.Remote == "" || s.Config.AutoStart) && s.Phase == "stopped" {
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
	if s.Phase != "running" || s.Config.Remote != "" {
		return false
	}
	a.mu.Lock()
	c, l := a.client, a.local
	a.mu.Unlock()
	message := ""
	if c != nil && !s.StudioLogin {
		message = shutdownWarning(ctx, c)
	}
	if l != nil && l.native.Busy() {
		message += " 退出会中断正在进行的本机任务，包括推理、媒体处理、配方生成、下载或定时任务。"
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
		s.StudioStarting = local.pending != nil
		s.StudioStopping = local.stopping
		s.OwnerLocked = local.loginRequired && (a.client == nil || s.StudioLogin)
	}
	a.mu.Unlock()
	if local != nil {
		s.ModelCount, s.ModelLoading = local.native.ModelState()
	}
	s.CanInstall = studio.CanInstall()
	s.CanInstallLlama = studio.CanInstallLlama(s.Home)
	s.LlamaDir, s.LlamaSource = studio.LlamaDir(s.Home, s.Config)
	s.Candidates = studio.Candidates(s.Home)
	s.Python = studio.Interpreter(s.Home, s.Config)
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

func normalize(c studio.Config) studio.Config {
	c.Remote = strings.TrimRight(strings.TrimSpace(c.Remote), "/")
	c.Python = strings.TrimSpace(c.Python)
	c.CacheDir = strings.TrimSpace(c.CacheDir)
	c.LlamaDir = strings.TrimSpace(c.LlamaDir)
	return c
}

func (a *App) ValidateConfig(c studio.Config) error {
	a.mu.Lock()
	previous := a.state.Config
	a.mu.Unlock()
	return normalize(c).ValidateChange(previous)
}

func (a *App) Configure(c studio.Config) error {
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

func (a *App) Install(component string, cfg studio.Config) error {
	cfg = normalize(cfg)
	cfg.Remote = ""
	switch component {
	case "studio":
		cfg.Python = ""
	case "llama":
		cfg.LlamaDir = ""
	default:
		return errors.New("未知的运行组件")
	}
	return a.begin(component, cfg)
}

func (a *App) Start() error { return a.begin("", studio.Config{}) }
func (a *App) begin(component string, cfg studio.Config) error {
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

func (a *App) manage(ctx context.Context, component string, cfg studio.Config, root string) {
	var err error
	var local *localSession
	defer func() {
		a.mu.Lock()
		gate, client := a.gate, a.client
		a.client = nil
		a.gate = nil
		a.state.Base = ""
		a.mu.Unlock()
		if gate != nil {
			closeAdvanced()
			gate.Close()
		} else if client != nil {
			client.Close()
		}
		if local != nil {
			local.close()
		}
		if err != nil && ctx.Err() == nil {
			a.log(studio.SafeLine(err.Error()))
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.state.Origin = ""
		a.state.Started = 0
		a.state.PID = 0
		a.state.StudioLogin = false
		a.state.PasswordRequired = false
		a.state.ManagedLogin = false
		a.proc = nil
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
			if err = studio.InstallLlama(ctx, root, cfg, a.log); err != nil || ctx.Err() != nil {
				return
			}
		} else {
			if err = studio.Install(ctx, root, a.log); err != nil || ctx.Err() != nil {
				return
			}
			cfg.Python = studio.InstalledPython(root)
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
	origin := cfg.Remote
	if origin == "" {
		local, err = a.startLocal(ctx, root, cfg)
		if err == nil {
			<-ctx.Done()
		}
		return
	}
	if ctx.Err() != nil {
		return
	}
	var c *studio.Client
	c, err = studio.NewClient(origin)
	if err != nil {
		return
	}
	a.mu.Lock()
	a.state.Origin = c.Origin
	a.client = c
	if ctx.Err() == nil {
		a.state.Phase = "login"
	}
	a.mu.Unlock()
	<-ctx.Done()
}

func (a *App) authenticate(ctx context.Context, c *studio.Client, user, password string) error {
	err := c.Login(ctx, user, password)
	a.mu.Lock()
	if a.client == c {
		a.state.PasswordRequired = errors.Is(err, studio.ErrChangeRequired)
		a.state.ManagedLogin = a.state.Config.Remote == "" && user == "unsloth" && (err == nil || a.state.PasswordRequired)
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	return a.openGateway(ctx, c)
}

func (a *App) openGateway(ctx context.Context, c *studio.Client) error {
	a.mu.Lock()
	if a.local != nil && c == a.client && a.state.StudioLogin && a.state.Phase == "running" {
		a.state.StudioLogin = false
		a.state.Phase = "running"
		a.state.PasswordRequired = false
		a.state.Error = ""
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	gate, err := gateway.Open(c)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if c != a.client || a.gate != nil || ctx.Err() != nil || a.state.Phase == "stopping" {
		gate.Close()
		return errors.New("会话已变更")
	}
	a.gate = gate
	a.state.Base = gate.Base
	a.state.Phase = "running"
	a.state.PasswordRequired = false
	a.state.Error = ""
	a.state.Started = time.Now().Unix()
	return nil
}
func (a *App) Login(username, password string) error {
	a.mu.Lock()
	c, phase, localLogin := a.client, a.state.Phase, a.state.StudioLogin
	a.mu.Unlock()
	if c == nil || phase != "login" && !(phase == "running" && localLogin) {
		return errors.New("当前实例未等待登录")
	}
	return a.authenticate(a.ctx, c, username, password)
}
func (a *App) connected() (*studio.Client, error) {
	a.mu.Lock()
	if a.state.StudioLogin {
		a.mu.Unlock()
		return nil, errLogin
	}
	if a.local != nil && (a.local.stopping || a.client == nil) {
		a.mu.Unlock()
		return nil, errStudioOff
	}
	defer a.mu.Unlock()
	if a.state.Phase != "running" || a.client == nil {
		return nil, errors.New("Studio 未连接")
	}
	return a.client, nil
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
	closeAdvanced()
	select {
	case <-done:
		return nil
	case <-time.After(25 * time.Second):
		return fmt.Errorf("停止超时，请检查 %s", filepath.Join(a.state.Home, "studio", "logs"))
	}
}
func (a *App) EncryptCredential(value string) (string, error) {
	a.mu.Lock()
	l := a.local
	owner := l != nil && a.state.Phase == "running" && !l.stopping && ((!l.loginRequired && (a.client == nil || a.state.StudioLogin)) || (a.state.ManagedLogin && !a.state.StudioLogin))
	a.mu.Unlock()
	if owner {
		return l.native.EncryptCredential(value)
	}
	return a.EncryptStudioCredential(value)
}
func (a *App) EncryptStudioCredential(value string) (string, error) {
	c, err := a.connected()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	defer cancel()
	return c.EncryptCredential(ctx, value)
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

func (a *App) ChangePassword(current, next string) error {
	a.mu.Lock()
	client, s := a.client, a.state
	a.mu.Unlock()
	if client == nil || (s.Phase != "running" && !(s.Phase == "login" && s.PasswordRequired)) {
		return errors.New("登录后才能重设密码")
	}
	root := ""
	if s.ManagedLogin && s.Config.Remote == "" {
		root = s.Home
	}
	ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
	defer cancel()
	if err := client.ChangePassword(ctx, current, next, root); err != nil {
		return err
	}
	closeAdvanced()
	if s.Phase == "login" || s.StudioLogin {
		return a.openGateway(ctx, client)
	}
	return nil
}
