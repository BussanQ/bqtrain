package workbench

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"bqtrain/internal/hostenv"
	"bqtrain/internal/native"
)

type applicationUpdates struct {
	sync.Mutex
	release        *hostenv.ApplicationRelease
	pkg            *hostenv.ApplicationPackage
	ready          *hostenv.ApplicationInstall
	cancel         context.CancelFunc
	phase, problem string
	done, total    int64
	checking       bool
	lookup         func(context.Context) (hostenv.ApplicationRelease, error)
	stage          func(context.Context, hostenv.ApplicationPackage, string, hostenv.ApplicationProgress) (hostenv.ApplicationInstall, error)
}

func (b *Workbench) updateSnapshot(desktop bool) M {
	u := &b.updates
	u.Lock()
	defer u.Unlock()
	return M{
		"desktop":     desktop,
		"version":     hostenv.AppVersion,
		"preferences": b.Owner.ReleasePreferences(desktop),
		"release":     u.release,
		"package":     u.pkg,
		"ready":       u.ready,
		"checking":    u.checking,
		"phase":       u.phase,
		"error":       u.problem,
		"done":        u.done,
		"total":       u.total,
		"running":     u.cancel != nil,
		"switchable":  desktop || b.RequestUpgrade != nil,
	}
}

var updateConflict = errors.New("应用更新状态已改变，请刷新后重试")

func (b *Workbench) queryRelease(ctx context.Context, desktop, manual bool) error {
	u := &b.updates
	u.Lock()
	prefs := b.Owner.ReleasePreferences(desktop)
	delay := map[string]time.Duration{"daily": 24 * time.Hour, "weekly": 7 * 24 * time.Hour}[prefs.Interval]
	if !manual && (delay == 0 || time.Since(time.UnixMilli(prefs.Checked)) < delay || u.ready != nil) {
		u.Unlock()
		return nil
	}
	if u.checking || u.cancel != nil {
		u.Unlock()
		return updateConflict
	}
	u.checking = true
	lookup := u.lookup
	u.Unlock()
	if lookup == nil {
		lookup = hostenv.CurrentRelease
	}
	release, e := lookup(ctx)
	u.Lock()
	defer u.Unlock()
	u.checking = false
	if ctx.Err() != nil {
		return ctx.Err()
	}
	prefs = b.Owner.ReleasePreferences(desktop)
	prefs.Checked = time.Now().UnixMilli()
	if save := b.Owner.SaveReleasePreferences(desktop, prefs); save != nil {
		return save
	}
	if e != nil {
		u.problem = e.Error()
		return e
	}
	u.release = &release
	u.pkg = release.Package(desktop)
	u.problem = ""
	if u.ready == nil {
		u.phase = ""
		u.done = 0
		u.total = 0
	}
	return nil
}

func (b *Workbench) changeUpdate(desktop bool, m M) error {
	u := &b.updates
	u.Lock()
	defer u.Unlock()
	action, tag := field(m, "action"), field(m, "tag")
	prefs := b.Owner.ReleasePreferences(desktop)
	switch action {
	case "preferences":
		prefs.Interval = field(m, "interval")
	case "undo":
		prefs.Ignored = ""
		prefs.Later = 0
	case "cancel":
		if u.cancel == nil || u.pkg == nil || u.pkg.Tag != tag {
			return updateConflict
		}
		u.cancel()
	case "skip", "later", "install":
		if u.checking || u.cancel != nil || u.release == nil || !u.release.Newer || tag != u.release.Tag {
			return updateConflict
		}
		if action == "install" {
			if m["confirmed"] != true || u.pkg == nil || u.pkg.SHA256 != field(m, "sha256") ||
				u.ready != nil && u.ready.Tag == tag {
				return updateConflict
			}
			return b.startApplicationInstall(*u.pkg)
		}
		if action == "skip" {
			prefs.Ignored = tag
		}
		if action == "later" {
			prefs.Later = time.Now().Add(24 * time.Hour).UnixMilli()
		}
	default:
		return errors.New("无效的应用更新操作")
	}
	if action == "cancel" {
		return nil
	}
	return b.Owner.SaveReleasePreferences(desktop, prefs)
}

// Caller holds updates.Mutex. Add the worker before Close starts waiting.
func (b *Workbench) startApplicationInstall(p hostenv.ApplicationPackage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return updateConflict
	}
	u := &b.updates
	ctx, cancel := context.WithCancel(b.ctx)
	u.cancel = cancel
	u.phase = "downloading"
	u.problem = ""
	u.done, u.total = 0, p.Size
	stage := u.stage
	if stage == nil {
		stage = func(ctx context.Context, p hostenv.ApplicationPackage, root string, report hostenv.ApplicationProgress) (hostenv.ApplicationInstall, error) {
			return p.Install(ctx, root, report)
		}
	}
	b.workers.Go(func() {
		defer cancel()
		installation, e := stage(ctx, p, b.root, func(phase string, done, total int64) {
			u.Lock()
			u.phase, u.done, u.total = phase, done, total
			u.Unlock()
		})
		u.Lock()
		defer u.Unlock()
		u.cancel = nil
		switch {
		case e == nil:
			u.phase = "ready"
			u.ready = &installation
		case ctx.Err() != nil:
			u.phase = "cancelled"
		default:
			u.phase = "failed"
			u.problem = hostenv.SafeLine(e.Error())
		}
	})
	return nil
}

// No on-disk preferences, browser payload or previous process may choose
// the path of a successor. Only a verified result of this session qualifies.
func (b *Workbench) InstalledApplication(
	ctx context.Context,
	tag string,
	desktop bool,
) (hostenv.ApplicationInstall, error) {
	u := &b.updates
	u.Lock()
	current := u.ready
	busy := u.cancel != nil || u.checking
	u.Unlock()
	if busy || current == nil || current.Tag != tag || desktop != current.Desktop || !b.Owner.OwnerActive() {
		return hostenv.ApplicationInstall{}, updateConflict
	}
	if e := current.Verify(ctx); e != nil {
		return hostenv.ApplicationInstall{}, e
	}
	return *current, nil
}

func (b *Workbench) applicationUpdate(w http.ResponseWriter, r *http.Request, a native.Identity, fromDesktop bool) {
	desktop := b.RequestShutdown == nil
	if !a.Owner || a.ID != native.OwnerID || access(r).limited || access(r).remote || !b.Owner.OwnerActive() {
		fail(w, 403, errors.New("仅限服务本机属主会话"))
		return
	}
	if desktop != fromDesktop {
		if r.Method == "GET" {
			reply(w, 200, M{"managed_by_desktop": true})
			return
		}
		fail(w, 403, errors.New("请从运行此工作区的桌面应用管理更新"))
		return
	}
	if r.Method == "GET" {
		reply(w, 200, b.updateSnapshot(desktop))
		return
	}
	if r.Method != "POST" {
		http.NotFound(w, r)
		return
	}
	m, e := read(r, 4096)
	if e != nil {
		fail(w, 400, e)
		return
	}
	switch action := field(m, "action"); action {
	case "check", "due":
		e = b.queryRelease(r.Context(), desktop, action == "check")
	case "activate":
		if desktop || b.RequestUpgrade == nil || m["confirmed"] != true ||
			!b.verifyTurnOwner(r, a, field(m, "password")) {
			fail(w, 403, errors.New("请使用当前本机属主的密码确认切换版本"))
			return
		}
		installed, err := b.InstalledApplication(r.Context(), field(m, "tag"), false)
		if err != nil {
			fail(w, 409, err)
			return
		}
		if b.Busy() {
			fail(w, 409, errors.New("仍有任务在运行，请完成或停止后再切换版本"))
			return
		}
		if !b.RequestUpgrade(installed) {
			fail(w, 409, updateConflict)
			return
		}
		reply(w, 200, M{"switching": true})
		_ = http.NewResponseController(w).Flush()
		b.RequestShutdown()
		return
	default:
		e = b.changeUpdate(desktop, m)
	}
	if e != nil {
		fail(w, 400, e)
		return
	}
	reply(w, 200, b.updateSnapshot(desktop))
}
