package browse

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/storage"
	cd "github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

type M = map[string]any

var ErrTab = errors.New("此标签页已关闭，请重新打开")

type tab struct {
	preview       *previewSession
	ctx           context.Context
	close         context.CancelFunc
	width, height int
	title, url    string
}
type Browser struct {
	mu          sync.Mutex
	parent      context.Context
	online      bool
	assetClient *http.Client
	root        context.Context
	cancel      context.CancelFunc
	gate        *gate
	tabs        map[string]*tab
	order       []string
}

func Executable() string {
	candidates := []string{os.Getenv("BQTRAIN_BROWSER")}
	switch runtime.GOOS {
	case "darwin":
		for _, name := range []string{"Google Chrome", "Chromium", "Microsoft Edge", "Brave Browser"} {
			candidates = append(candidates, "/Applications/"+name+".app/Contents/MacOS/"+name)
		}
	case "windows":
		for _, root := range []string{os.Getenv("PROGRAMFILES"), os.Getenv("PROGRAMFILES(X86)"), os.Getenv("LOCALAPPDATA")} {
			candidates = append(
				candidates,
				filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
	}
	for _, cmd := range []string{"chromium", "chromium-browser", "google-chrome", "microsoft-edge", "brave-browser"} {
		if exe, e := exec.LookPath(cmd); e == nil {
			candidates = append(candidates, exe)
		}
	}
	for _, file := range candidates {
		if st, e := os.Stat(file); filepath.IsAbs(file) && e == nil && st.Mode().IsRegular() {
			return file
		}
	}
	return ""
}

func New(parent context.Context, online bool) *Browser {
	return &Browser{parent: parent, online: online}
}

func (b *Browser) start() error {
	if b.root != nil && b.root.Err() == nil {
		return nil
	}
	b.shutdown()
	path := Executable()
	if path == "" {
		return errors.New("请安装 Chromium、Chrome 或 Edge，或设置 BQTRAIN_BROWSER")
	}
	g, e := newGate(b.parent, !b.online)
	if e != nil {
		return e
	}
	// A fresh browser profile and a private pipe. Never reuse an existing
	// browser's port, keychain, extension storage or login cookies.
	var diagnostics io.Writer = io.Discard
	if os.Getenv("BQTRAIN_BROWSER_TEST") == "1" {
		diagnostics = os.Stderr
	}
	alloc, release := cd.NewExecAllocator(
		b.parent,
		cd.ExecPath(path),
		cd.NoFirstRun,
		cd.NoDefaultBrowserCheck,
		cd.Headless,
		cd.Flag("disable-gpu", os.Getenv("BQTRAIN_BROWSER_DISABLE_GPU") == "1"),
		cd.Flag("no-sandbox", false),
		cd.Flag("disable-extensions", true),
		cd.Flag("disable-sync", true),
		cd.Flag(
			"disable-default-apps",
			true,
		),
		cd.Flag("disable-component-update", true),
		cd.Flag("disable-background-networking", true),
		cd.Flag("disable-breakpad", true),
		cd.Flag("disable-dev-shm-usage", true),
		cd.Flag("disable-quic", true),
		cd.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
		cd.Flag("use-mock-keychain", true),
		cd.Flag("password-store", "basic"),
		cd.Flag("proxy-bypass-list", "<-loopback>"),
		cd.ProxyServer("http://"+g.server.Addr),
		cd.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1"),
		cd.CombinedOutput(diagnostics),
	)
	root, stop := cd.NewContext(
		alloc,
		cd.WithErrorf(func(format string, args ...any) { fmt.Fprintf(diagnostics, format+"\n", args...) }),
	)
	b.gate, b.root = g, root
	b.cancel = func() { stop(); release() }
	b.tabs = map[string]*tab{}
	timer := time.AfterFunc(20*time.Second, release)
	defer timer.Stop()
	if e := cd.Do(root); e != nil {
		b.shutdown()
		return fmt.Errorf("浏览器启动失败：%w", e)
	}
	if _, e := cdp.Call(root, cd.FromContext(root).Browser, browser.SetDownloadBehavior, browser.SetDownloadBehaviorParams{Behavior: browser.SetDownloadBehaviorBehaviorDeny}); e != nil {
		b.shutdown()
		return e
	}
	return nil
}

func (b *Browser) shutdown() {
	if b.gate != nil {
		b.gate.close()
		b.gate = nil
	}
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	b.root, b.order, b.tabs = nil, nil, nil
}
func (b *Browser) Close() { b.mu.Lock(); defer b.mu.Unlock(); b.shutdown() }

func (b *Browser) state() M {
	rows := []M{}
	for _, id := range b.order {
		row := b.tabs[id]
		rows = append(rows, M{"id": id, "url": row.url, "title": row.title, "width": row.width, "height": row.height})
	}
	return M{"tabs": rows, "available": Executable() != "", "running": b.root != nil && b.root.Err() == nil}
}

type Command struct {
	App            bool    `json:"-"`
	AppReply       M       `json:"-"`
	Expect         string  `json:"expected_url"`
	Action         string  `json:"action"`
	ID             string  `json:"id"`
	URL            string  `json:"url"`
	Text           string  `json:"text"`
	Width          int     `json:"width"`
	Height         int     `json:"height"`
	X              float64 `json:"x"`
	Y              float64 `json:"y"`
	DX             float64 `json:"dx"`
	DY             float64 `json:"dy"`
	HTML           string  `json:"-"`
	Preview        bool    `json:"-"`
	ExternalAssets bool    `json:"-"`
}

func (b *Browser) drop(id string) {
	if t := b.tabs[id]; t != nil {
		delete(b.tabs, id)
		for i, k := range b.order {
			if k == id {
				b.order = append(b.order[:i], b.order[i+1:]...)
				break
			}
		}
		t.close()
	}
}
func (b *Browser) Do(parent context.Context, c Command) (M, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	switch c.Action {
	case "state":
		return b.state(), nil
	case "shutdown":
		b.shutdown()
		return b.state(), nil
	case "close":
		b.drop(c.ID)
		if len(b.tabs) == 0 {
			b.shutdown()
		}
		return b.state(), nil
	}
	if e := b.start(); e != nil {
		return nil, e
	}
	if c.Action == "grant" {
		if e := b.gate.allow(c.URL); e != nil {
			return nil, e
		}
		return b.state(), nil
	}
	if c.Preview && (b.online || c.App) {
		return nil, ErrPrivate
	}
	if c.Preview && c.Action == "navigate" {
		if b.tabs[c.ID] == nil {
			return nil, ErrTab
		}
		b.drop(c.ID)
		c.Action = "open"
	}
	if c.Action == "open" {
		if len(b.tabs) >= 12 {
			return nil, errors.New("请先关闭不使用的标签页")
		}
		var opts []cd.ContextOption
		var session *previewSession
		if c.Preview {
			session = &previewSession{external: c.ExternalAssets, client: b.assetClient}
			if session.client == nil {
				session.client = publicAssetClient()
			}
			opts = append(opts, cd.WithChildTargets(session.watchChild))
		}
		ctx, stop := cd.NewContext(b.root, opts...)
		if e := cd.Do(ctx); e != nil {
			stop()
			return nil, e
		}
		id := make([]byte, 16)
		_, _ = rand.Read(id)
		c.ID = hex.EncodeToString(id)
		b.tabs[c.ID] = &tab{ctx: ctx, close: stop}
		b.order = append(b.order, c.ID)
		if c.Preview {
			t := b.tabs[c.ID]
			t.preview = session
			if e := session.watch(t.ctx, cd.FromContext(t.ctx).Target); e != nil {
				b.drop(c.ID)
				return nil, e
			}
		}
	}
	t := b.tabs[c.ID]
	if t == nil {
		return nil, ErrTab
	}
	ctx, cancel := context.WithTimeout(t.ctx, 25*time.Second)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	if c.Action == "open" || c.Action == "resize" {
		w, h := c.Width, c.Height
		if w == 0 {
			w = 1120
		}
		if h == 0 {
			h = 760
		}
		t.width, t.height = max(320, min(1920, w)), max(240, min(1440, h))
		if err := cd.Do(ctx, cd.EmulateViewport(int64(t.width), int64(t.height))); err != nil {
			b.drop(c.ID)
			return nil, err
		}
	}
	result, e := b.action(ctx, c, t)
	if e != nil {
		if c.Action == "open" {
			b.drop(c.ID)
		}
		return nil, e
	}
	result["id"] = c.ID
	result["tabs"] = b.state()["tabs"]
	return result, nil
}

var keys = map[string]string{
	"Enter":      kb.Enter,
	"Escape":     kb.Escape,
	"Tab":        kb.Tab,
	"Backspace":  kb.Backspace,
	"Delete":     kb.Delete,
	"ArrowUp":    kb.ArrowUp,
	"ArrowDown":  kb.ArrowDown,
	"ArrowLeft":  kb.ArrowLeft,
	"ArrowRight": kb.ArrowRight,
	"PageUp":     kb.PageUp,
	"PageDown":   kb.PageDown,
	"Home":       kb.Home,
	"End":        kb.End,
}

func (b *Browser) action(ctx context.Context, c Command, t *tab) (M, error) {
	if c.Expect != "" {
		actual, e := cd.Run(ctx, cd.Location())
		if e != nil || actual != c.Expect {
			return nil, errors.New("标签页已跳转，请重新检查网址和页面内容")
		}
	}
	target := cd.FromContext(t.ctx).Target
	var e error
	info := M{"width": t.width, "height": t.height}
	switch c.Action {
	case "open", "navigate":
		if !b.online {
			if c.HTML == "" || c.URL != "" {
				return nil, ErrAddress
			}
			// Commit a document with an opaque origin before creating a
			// sandboxed child frame. A new tab has no committed site yet.
			if err := cd.Do(ctx, cd.Navigate("data:text/html;charset=utf-8,%3C!doctype%20html%3E")); err != nil {
				return nil, err
			}
			tree, err := cdp.Call(ctx, target, page.GetFrameTree, cdp.Empty{})
			if err != nil {
				return nil, err
			}
			_, e = cdp.Call(
				ctx,
				target,
				page.SetDocumentContent,
				page.SetDocumentContentParams{FrameID: tree.FrameTree.Frame.ID, HTML: c.HTML},
			)
		} else if c.URL != "" {
			u, err := Address(c.URL)
			if err != nil {
				return nil, err
			}
			if _, err = b.gate.target(ctx, authority(u)); err != nil {
				return nil, err
			}
			e = cd.Do(ctx, cd.Navigate(u.String()))
		}
	case "reload":
		e = cd.Do(ctx, cd.Reload())
	case "back":
		e = cd.Do(ctx, cd.NavigateBack())
	case "forward":
		e = cd.Do(ctx, cd.NavigateForward())
	case "stop":
		e = cd.Do(ctx, cd.Stop())
	case "clear-console":
		if t.preview == nil {
			return nil, ErrPrivate
		}
	case "resize", "frame":
	case "click", "hover", "scroll", "down", "up":
		if c.X < 0 || c.Y < 0 || c.X >= float64(t.width) || c.Y >= float64(t.height) || c.DY < -5000 || c.DY > 5000 ||
			c.DX < -5000 ||
			c.DX > 5000 {
			return nil, errors.New("操作超出窗口范围")
		}
		switch c.Action {
		case "click":
			e = cd.Do(ctx, cd.MouseClickXY(c.X, c.Y))
		case "scroll":
			e = cd.Do(
				ctx,
				cd.MouseEvent(
					input.DispatchMouseEventTypeMouseWheel,
					c.X,
					c.Y,
					func(p *input.DispatchMouseEventParams) { p.DeltaX, p.DeltaY = c.DX, c.DY },
				),
			)
		case "hover":
			e = cd.Do(ctx, cd.MouseEvent(cd.MouseMoved, c.X, c.Y))
		default:
			phase := cd.MousePressed
			if c.Action == "up" {
				phase = cd.MouseReleased
			}
			e = cd.Do(
				ctx,
				cd.MouseEvent(
					phase,
					c.X,
					c.Y,
					func(p *input.DispatchMouseEventParams) { p.Button = input.MouseButtonLeft; p.ClickCount = 1 },
				),
			)
		}
	case "type":
		if len(c.Text) > 32768 {
			return nil, errors.New("输入过长")
		}
		_, e = cdp.Call(ctx, target, input.InsertText, input.InsertTextParams{Text: c.Text})
	case "key":
		key, ok := keys[c.Text]
		if !ok {
			return nil, errors.New("不支持此按键")
		}
		e = cd.Do(ctx, cd.KeyEvent(key))
	case "inspect":
		if !b.online {
			return nil, ErrPrivate
		}
		info, e := cd.Run(
			ctx,
			cd.Evaluate[M](
				`(()=>({text:document.body?.innerText.slice(0,30000)||"",controls:[...document.querySelectorAll('button,a[href],input:not([type=password]),textarea,select,[role=button]')].flatMap(el=>{const r=el.getBoundingClientRect(),x=r.x+r.width/2,y=r.y+r.height/2;return r.width&&r.height&&x>0&&y>0&&x<innerWidth&&y<innerHeight?[{label:(el.ariaLabel||el.innerText||el.placeholder||el.title||el.tagName).slice(0,100),x:Math.floor(x),y:Math.floor(y)}]:[]}).slice(0,80)}))()`,
			),
		)
		if e != nil {
			return nil, e
		}
		info["url"], info["title"] = t.url, t.title
		return info, nil
	case "text":
		text, e := cd.Run(ctx, cd.Evaluate[string](`document.body ? document.body.innerText.slice(0,40000) : ""`))
		return M{"text": text, "url": t.url, "title": t.title}, e
	case "selection":
		text, e := cd.Run(ctx, cd.Evaluate[string](`String(window.getSelection()||"").slice(0,40000)`))
		return M{"text": text}, e
	case "site", "clear-site":
		if !b.online {
			return nil, ErrPrivate
		}
		current, e := cd.Run(ctx, cd.Location())
		if e != nil {
			return nil, e
		}
		u, e := Address(current)
		if e != nil {
			return nil, e
		}
		origin := u.Scheme + "://" + u.Host
		if c.Action == "clear-site" {
			if c.URL != current {
				return nil, errors.New("页面地址已变化，请重新确认")
			}
			_, e = cdp.Call(
				ctx,
				target,
				storage.ClearDataForOrigin,
				storage.ClearDataForOriginParams{Origin: origin, StorageTypes: "all"},
			)
			return M{"cleared": e == nil}, e
		}
		res, e := cdp.Call(ctx, target, network.GetCookies, network.GetCookiesParams{URLs: []string{current}})
		return M{"origin": origin, "cookies": len(res.Cookies)}, e
	case "clear-cookies":
		_, e = cdp.Call(ctx, target, network.ClearBrowserCookies, cdp.Empty{})
		return M{"cleared": e == nil}, e
	default:
		return nil, errors.New("未知浏览器操作")
	}
	if e != nil {
		return nil, e
	}
	if c.Action != "frame" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(55 * time.Millisecond):
		}
	}
	history, err := cd.Run(ctx, cd.NavigationEntries())
	if err == nil && history.CurrentIndex >= 0 && int(history.CurrentIndex) < len(history.Entries) {
		current := history.Entries[history.CurrentIndex]
		if b.online && current.URL != "about:blank" {
			if _, e := Address(current.URL); e != nil {
				return nil, e
			}
			t.url = current.URL
		} else {
			t.url = ""
		}
		info["back"], info["forward"] = history.CurrentIndex > 0, int(history.CurrentIndex)+1 < len(history.Entries)
	}
	t.title, _ = cd.Run(ctx, cd.Title())
	if len(t.title) > 512 {
		t.title = string([]rune(t.title)[:min(240, len([]rune(t.title)))])
	}
	if c.App {
		if b.online {
			return nil, ErrPrivate
		}
		reply, err := json.Marshal(c.AppReply)
		if err != nil {
			return nil, err
		}
		pending, err := cd.Run(ctx, cd.Evaluate[M]("window.bqExchange("+string(reply)+")||{}"))
		if err != nil {
			return nil, errors.New("应用通信中断，请重新打开")
		}
		if len(pending) > 0 {
			info["proposal"] = pending
		}
	}
	quality := int64(85)
	shot, err := cdp.Call(
		ctx,
		target,
		page.CaptureScreenshot,
		page.CaptureScreenshotParams{Format: page.CaptureScreenshotFormatJpeg, Quality: &quality},
	)
	if err != nil {
		return nil, err
	}
	if t.preview != nil {
		info["console"] = t.preview.status(c.Action == "clear-console")
	}
	info["title"], info["url"], info["image"] = t.title, t.url, shot.Data
	return info, nil
}
