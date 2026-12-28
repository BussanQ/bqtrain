// Package workbench hosts the same Go workspace in Wails and in bqtraind.
package workbench

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

type M = native.M

var ErrOwner = errors.New("无法确认旧工作区归属，请恢复原有 local.key 或使用新的 BQTRAIN_HOME")

type Workbench struct {
	// Set only by the standalone command before opening its listener.
	RequestShutdown func()
	RequestUpgrade  func(hostenv.ApplicationInstall) bool
	updates         applicationUpdates
	ConfirmTurn     func(mode string) bool
	Owner           *native.Service
	assets          fs.FS
	root            string
	cfg             hostenv.Config
	started         time.Time
	lock            *os.File
	ctx             context.Context
	cancel          context.CancelFunc
	log             func(string)
	sessions        sessions
	mu              sync.Mutex
	closed          bool
	members         map[string]*native.Service
	server          *http.Server
	listenerID      string
	tunnel          *tunnel
	endpoint        string
	options         Options
	journal         *journal
	logMu           sync.Mutex
	logs            []string
	workers         sync.WaitGroup
	startOnce       sync.Once
}

func Open(ctx context.Context, root string, cfg hostenv.Config, assets fs.FS, log func(string)) (*Workbench, error) {
	if hostenv.WorkspaceLocked(root) {
		return nil, ErrOwner
	}
	lock, err := hostenv.LockWorkspace(root)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	b := &Workbench{
		root:    root,
		assets:  assets,
		lock:    lock,
		ctx:     ctx,
		cancel:  cancel,
		cfg:     cfg,
		started: time.Now(),
		members: map[string]*native.Service{},
	}
	b.journal = openJournal(root)
	b.log = func(line string) {
		b.journal.write("service", line)
		text := hostenv.SafeLine(line)
		b.logMu.Lock()
		if len(b.logs) >= 400 {
			b.logs = append([]string(nil), b.logs[100:]...)
		}
		b.logs = append(b.logs, time.Now().Format("15:04:05")+"  "+text)
		b.logMu.Unlock()
		if log != nil {
			log(text)
		}
	}
	owner, err := native.New(ctx, root, cfg, b.log)
	if err != nil {
		cancel()
		b.journal.close()
		lock.Close()
		return nil, err
	}
	b.Owner = owner
	owner.Diagnostic = b.journal.write
	b.journal.write("service", "本机 Go 工作区就绪")
	owner.AttachUI(assets)
	b.sessions.init(ctx)
	owner.OwnerActive = func() bool { return ctx.Err() == nil }
	owner.SaveTraining = func(file, backend string) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed {
			return ErrOwner
		}
		cfg := b.cfg
		cfg.Python = file
		cfg.TrainingBackend = backend
		if err := cfg.Save(b.root); err != nil {
			return err
		}
		b.cfg = cfg
		return nil
	}
	owner.SaveLlamaDir = func(path string) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed {
			return ErrOwner
		}
		config := b.cfg
		config.LlamaDir = path
		if err := config.Save(b.root); err != nil {
			return err
		}
		b.cfg = config
		return nil
	}
	return b, nil
}

func (b *Workbench) Start() {
	b.startOnce.Do(func() {
		b.Owner.StartScheduler(b.Owner.OwnerActive)
		ids, e := b.Owner.MemberWorkspaces()
		if e != nil {
			b.log("未能恢复成员任务：" + e.Error())
			return
		}
		for _, id := range ids {
			// Logins which have never created data need no background service.
			st, e := os.Lstat(filepath.Join(b.root, "accounts", id, "workspace", "bqtrain.db"))
			if e != nil || !st.Mode().IsRegular() {
				continue
			}
			if _, e = b.workspace(native.Identity{ID: id}); e != nil {
				b.log("未能恢复成员工作区 " + id + "：" + e.Error())
			}
		}
	})
}

// Desktop is reachable only through the per-process capability gateway.
func (b *Workbench) Desktop(w http.ResponseWriter, r *http.Request) {
	if !b.Owner.OwnerActive() {
		fail(w, 401, ErrOwner)
		return
	}
	a := native.Identity{Owner: true, Name: "本机属主", ID: native.OwnerID}
	b.dispatch(w, r, a, true)
}

func (b *Workbench) workspace(a native.Identity) (*native.Service, error) {
	if a.Owner {
		return b.Owner, nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || !b.Owner.MemberWorkspaceEnabled(a.ID) {
		return nil, ErrOwner
	}
	if member, ok := b.members[a.ID]; ok {
		return member, nil
	}
	if len(a.ID) != 48 || !filepath.IsLocal(a.ID) || filepath.Base(a.ID) != a.ID {
		return nil, ErrOwner
	}
	root := b.root
	for _, sub := range []string{"accounts", a.ID} {
		root = filepath.Join(root, sub)
		if e := os.Mkdir(root, 0700); e != nil && !os.IsExist(e) {
			return nil, e
		}
		if st, e := os.Lstat(root); e != nil || !st.IsDir() {
			return nil, ErrOwner
		}
	}
	// Each account gets its own database, artifacts, encryption key, and task scheduler.
	dir, _ := hostenv.LlamaDir(b.root, b.cfg)
	cfg := hostenv.Config{Python: b.Owner.TrainingPython(), LlamaDir: dir}
	member, e := native.NewMember(b.ctx, root, cfg, b.Owner, a.ID)
	if e != nil {
		return nil, e
	}
	member.AttachUI(b.assets)
	member.StartScheduler(member.OwnerActive)
	b.members[a.ID] = member
	return member, nil
}

func (b *Workbench) state(a native.Identity) M {
	b.mu.Lock()
	cfg := b.cfg
	b.mu.Unlock()
	result := M{
		"phase":       "running",
		"platform":    runtime.GOOS,
		"started":     b.started.Unix(),
		"config":      hostenv.Config{},
		"candidates":  []string{},
		"error":       "",
		"python":      "",
		"home":        "",
		"llamaDir":    "",
		"llamaSource": "",
	}
	if a.Owner {
		dir, source := hostenv.LlamaDir(b.root, cfg)
		count, loading := b.Owner.ModelState()
		result["modelCount"], result["modelLoading"], result["pid"] = count, loading, b.Owner.TrainingPID()
		result["llamaDir"], result["llamaSource"] = dir, source
		result["home"], result["python"], result["config"] = b.root, b.Owner.TrainingPython(), cfg
		result["canManageTraining"] = b.Owner.SaveTraining != nil
		result["longPaths"] = hostenv.WindowsPathState()
		result["candidates"] = hostenv.Candidates(b.root)
	}
	return result
}

func (b *Workbench) Busy() bool {
	b.updates.Lock()
	updating := b.updates.cancel != nil
	b.updates.Unlock()
	if updating || b.Owner.Busy() {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, member := range b.members {
		if member.Busy() {
			return true
		}
	}
	return false
}

func (b *Workbench) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.mu.Unlock()
	b.cancel()
	b.StopWeb()
	b.stopTunnel()
	b.workers.Wait()
	for _, member := range b.members {
		member.Close()
	}
	b.Owner.Close()
	b.journal.write("service", "工作区已关闭")
	b.journal.close()
	b.lock.Close()
}
