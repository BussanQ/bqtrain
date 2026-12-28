package browse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	cd "github.com/chromedp/chromedp"
)

const (
	maxConsoleLines    = 160
	maxPreviewRequests = 100
	maxPreviewItem     = 16 << 20
	maxPreviewBytes    = 48 << 20
)

type previewSession struct {
	mu                         sync.Mutex
	external                   bool
	lines                      []M
	discarded, blocked, errors int
	requests, used             int
	client                     *http.Client
}

func compactLine(text string, n int) string {
	if len(text) <= n {
		return text
	}
	for n > 0 && !utf8.RuneStart(text[n]) {
		n--
	}
	return strings.Clone(text[:n]) + "…"
}
func (p *previewSession) record(kind, text, location string, line, column int64) {
	if text == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if kind == "blocked" {
		p.blocked++
	}
	if kind == "error" || kind == "exception" {
		p.errors++
	}
	if len(p.lines) >= maxConsoleLines {
		p.lines = p.lines[1:]
		p.discarded++
	}
	entry := M{"kind": kind, "text": compactLine(text, 2048), "line": line, "column": column}
	if u, e := Address(location); e == nil {
		entry["site"] = compactLine(u.Host, 255)
	}
	p.lines = append(p.lines, entry)
}
func (p *previewSession) status(clear bool) M {
	p.mu.Lock()
	defer p.mu.Unlock()
	if clear {
		p.lines = nil
		p.discarded, p.blocked, p.errors = 0, 0, 0
	}
	return M{
		"lines":     append([]M{}, p.lines...),
		"discarded": p.discarded,
		"blocked":   p.blocked,
		"errors":    p.errors,
		"external":  p.external,
		"requests":  p.requests,
		"bytes":     p.used,
	}
}

func publicAssetClient() *http.Client {
	return &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{
		DialContext: DialPublic, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10, TLSHandshakeTimeout: 6 * time.Second,
	}, CheckRedirect: func(next *http.Request, via []*http.Request) error {
		if len(via) > 4 {
			return errors.New("资源重定向次数过多")
		}
		if _, e := Address(next.URL.String()); e != nil {
			return e
		}
		if via[0].URL.Scheme == "https" && next.URL.Scheme != "https" {
			return ErrAddress
		}
		next.Header.Del("Referer")
		return nil
	}}
}

// The browser stays behind its unconditional offline proxy. On a confirmed
// run Go can supply a small set of public static resources. Do not forward
// headers, request bodies, cookies, authentication or browser state.
func (p *previewSession) load(
	ctx context.Context,
	kind network.ResourceType,
	method, raw string,
) ([]byte, string, error) {
	if !p.external || method != "GET" {
		return nil, "", ErrPrivate
	}
	switch kind {
	case network.ResourceTypeImage,
		network.ResourceTypeScript,
		network.ResourceTypeStylesheet,
		network.ResourceTypeFont,
		network.ResourceTypeMedia:
	default:
		return nil, "", ErrPrivate
	}
	u, e := Address(raw)
	if e != nil {
		return nil, "", e
	}
	p.mu.Lock()
	if p.requests >= maxPreviewRequests || p.used >= maxPreviewBytes {
		p.mu.Unlock()
		return nil, "", errors.New("预览资源用量已达上限")
	}
	p.requests++
	p.mu.Unlock()
	request, e := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if e != nil {
		return nil, "", ErrAddress
	}
	request.Header.Set("Accept", "*/*")
	response, e := p.client.Do(request)
	if e != nil {
		return nil, "", errors.New("无法从公网读取资源")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("HTTP %d", response.StatusCode)
	}
	if response.ContentLength > maxPreviewItem {
		return nil, "", errors.New("单个资源超过 16 MiB")
	}
	media, _, e := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if e != nil || !validAssetType(kind, media) {
		return nil, "", errors.New("资源格式不匹配")
	}
	data, e := io.ReadAll(io.LimitReader(response.Body, maxPreviewItem+1))
	if e != nil {
		return nil, "", errors.New("资源传输失败")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(data) > maxPreviewItem || len(data) > maxPreviewBytes-p.used {
		p.used = maxPreviewBytes
		return nil, "", errors.New("资源超出预览容量")
	}
	p.used += len(data)
	return data, media, nil
}
func validAssetType(kind network.ResourceType, m string) bool {
	switch kind {
	case network.ResourceTypeScript:
		return m == "application/javascript" || m == "text/javascript" || m == "application/ecmascript" ||
			m == "text/ecmascript"
	case network.ResourceTypeStylesheet:
		return m == "text/css"
	case network.ResourceTypeImage:
		return strings.HasPrefix(m, "image/")
	case network.ResourceTypeFont:
		return strings.HasPrefix(m, "font/") || strings.HasPrefix(m, "application/font-") ||
			m == "application/octet-stream" ||
			m == "application/x-font-ttf"
	case network.ResourceTypeMedia:
		return strings.HasPrefix(m, "audio/") || strings.HasPrefix(m, "video/")
	}
	return false
}

// Sandboxed iframes can have separate targets. Listen before Chromium
// releases a new child so the first blocked load or exception isn't lost.
func (p *previewSession) watchChild(ctx context.Context, child *cd.Target, info *target.Info) error {
	if info.Type != "iframe" {
		return nil
	}
	return p.watch(ctx, child)
}
func (p *previewSession) watch(tabCtx context.Context, target *cd.Target) error {
	armed := make(chan struct{})
	consoles := cdp.Events(tabCtx, target, runtime.ConsoleAPICalled)
	exceptions := cdp.Events(tabCtx, target, runtime.ExceptionThrown)
	logs := cdp.Events(tabCtx, target, log.EntryAdded)
	go func() {
		waiting := p.external
		for msg, err := range consoles {
			if err != nil {
				return
			}
			var values []string
			for _, arg := range msg.Args[:min(16, len(msg.Args))] {
				if arg == nil {
					continue
				}
				value := arg.Description
				if len(arg.Value) > 0 {
					if len(arg.Value) > 2048 || json.Unmarshal(arg.Value, &value) != nil {
						value = string(arg.Value)
					}
				}
				values = append(values, compactLine(value, 2048))
			}
			if waiting && len(values) == 1 && values[0] == "bq-preview-waiting" && msg.Type == "debug" {
				waiting = false
				select {
				case <-tabCtx.Done():
					return
				case <-armed:
				}
				// Run only the fixed one-shot bootstrap in the sandbox that
				// announced readiness, with no access to its parent context.
				result, e := cdp.Call(
					tabCtx,
					target,
					runtime.Evaluate,
					runtime.EvaluateParams{
						ContextID:  msg.ExecutionContextID,
						Expression: "setTimeout(window.bqPreviewStart,0)",
					},
				)
				if e != nil || result.ExceptionDetails != nil {
					p.record("error", "未能启动预览，请重新运行", "", 0, 0)
				}
				continue
			}
			var line, col int64
			var location string
			if msg.StackTrace != nil && len(msg.StackTrace.CallFrames) > 0 {
				frame := msg.StackTrace.CallFrames[0]
				line, col, location = frame.LineNumber+1, frame.ColumnNumber+1, frame.URL
			}
			p.record(string(msg.Type), strings.Join(values, " "), location, line, col)
		}
	}()
	go func() {
		for msg, err := range exceptions {
			if err != nil {
				return
			}
			d := msg.ExceptionDetails
			if d == nil {
				continue
			}
			value := d.Text
			if d.Exception != nil && d.Exception.Description != "" {
				value = d.Exception.Description
			}
			p.record("exception", value, d.URL, d.LineNumber+1, d.ColumnNumber+1)
		}
	}()
	go func() {
		for msg, err := range logs {
			if err != nil {
				return
			}
			d := msg.Entry
			if d == nil {
				continue
			}
			kind := string(d.Level)
			if d.Source == "security" && strings.Contains(strings.ToLower(d.Text), "content security policy") {
				kind = "blocked"
			}
			p.record(kind, d.Text, d.URL, d.LineNumber+1, 0)
		}
	}()
	if _, err := cdp.Call(tabCtx, target, runtime.Enable, cdp.Empty{}); err != nil {
		return err
	}
	if _, err := cdp.Call(tabCtx, target, log.Enable, cdp.Empty{}); err != nil {
		return err
	}
	if !p.external {
		return nil
	}
	events := cdp.Events(tabCtx, target, fetch.RequestPaused)
	// Service requests off the CDP read loop with bounded concurrency.
	go func() {
		slots := make(chan struct{}, 4)
		for event, err := range events {
			if err != nil {
				return
			}
			select {
			case slots <- struct{}{}:
			case <-tabCtx.Done():
				return
			}
			go func(ev fetch.EventRequestPaused) {
				defer func() { <-slots }()
				ctx, cancel := context.WithTimeout(tabCtx, 15*time.Second)
				defer cancel()
				data, media, err := p.load(ctx, ev.ResourceType, ev.Request.Method, ev.Request.URL)
				if err != nil {
					p.record("blocked", string(ev.ResourceType)+" · "+err.Error(), ev.Request.URL, 0, 0)
					_, _ = cdp.Call(
						tabCtx,
						target,
						fetch.FailRequest,
						fetch.FailRequestParams{RequestID: ev.RequestID, ErrorReason: network.ErrorReasonBlockedByClient},
					)
					return
				}
				_, _ = cdp.Call(ctx, target, fetch.FulfillRequest, fetch.FulfillRequestParams{
					RequestID: ev.RequestID, ResponseCode: 200, Body: data,
					ResponseHeaders: []*fetch.HeaderEntry{
						{Name: "Content-Type", Value: media}, {Name: "Access-Control-Allow-Origin", Value: "*"},
						{Name: "Cache-Control", Value: "no-store"}, {Name: "X-Content-Type-Options", Value: "nosniff"},
					},
				})
			}(event)
		}
	}()
	_, err := cdp.Call(tabCtx, target, fetch.Enable, fetch.EnableParams{Patterns: []*fetch.RequestPattern{
		{URLPattern: "https://*"}, {URLPattern: "http://*"},
	}})
	if err == nil {
		close(armed)
	}
	return err
}
