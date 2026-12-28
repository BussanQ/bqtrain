package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

const loginCallback = "/api/mcp/servers/oauth/callback"

var signInRequired = errors.New("请先登录该连接器")

type connectorLogins struct {
	sync.Mutex
	flows map[string]*connectorFlow
	renew sync.Mutex
}
type connectorGrant struct {
	Configuration            *oauth2.Config
	Token                    *oauth2.Token
	Server, Issuer, Resource string
}
type connectorFlow struct {
	sync.Mutex
	grant                                       connectorGrant
	id, server, revision, state, verifier, link string
	status, message                             string
	manual                                      bool
	expires                                     time.Time
	ctx                                         context.Context
	cancel                                      context.CancelFunc
}

func (f *connectorFlow) snapshot() M {
	f.Lock()
	defer f.Unlock()
	data := M{
		"flow_id":    f.id,
		"server_id":  f.server,
		"status":     f.status,
		"error":      f.message,
		"expires_at": f.expires.UnixMilli(),
	}
	if f.status == "pending" {
		data["authorization_url"] = f.link
		data["redirect_uri"] = f.grant.Configuration.RedirectURL
		data["issuer"] = f.grant.Issuer
		data["dropbox_code_required"] = f.manual
	}
	return data
}

func (f *connectorFlow) finish(status, message string) {
	f.Lock()
	if f.status == "pending" || f.status == "exchanging" {
		f.status, f.message = status, message
		f.verifier, f.link, f.state = "", "", ""
		f.grant = connectorGrant{}
	}
	f.Unlock()
	f.cancel()
}
func (s *Service) startConnectorLogin(r *http.Request, id string, m M) (M, error) {
	if !s.cfg.Tools || !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	cfg, e := connector(s.db, id)
	if e != nil || cfg["use_oauth"] != true {
		return nil, errors.New("当前服务器未配置 OAuth")
	}
	if expected := str(m, "if_updated_at"); expected != "" && expected != str(cfg, "updated_at") {
		return nil, noAccess
	}
	secret, e := s.secret(s.db, oauthClientSecret, id, "")
	if e != nil {
		return nil, invalidCredential
	}
	app := knownConnector(str(cfg, "connector_id"))
	isManual := app.id == "dropbox" && m["manual"] == true
	redirect := ""
	var listener net.Listener
	var authority string
	if !isManual {
		port := num(cfg, "oauth_callback_port")
		if port == 0 && str(cfg, "oauth_client_id") != "" && app.category != "Google" {
			port = 41719
		}
		listener, e = net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if e != nil {
			return nil, errors.New("授权回调端口不可用，请更换端口或关闭进行中的授权")
		}
		defer func() {
			if listener != nil {
				listener.Close()
			}
		}()
		host := "127.0.0.1"
		if str(cfg, "oauth_callback_host") == "localhost" {
			host = "localhost"
		}
		authority = net.JoinHostPort(host, strconv.Itoa(listener.Addr().(*net.TCPAddr).Port))
		redirect = "http://" + authority + loginCallback
	}
	discover, end := context.WithTimeout(r.Context(), 40*time.Second)
	defer end()
	client, issuer, resource, e := connectorOAuth(discover, cfg, secret, redirect)
	if e != nil {
		return nil, e
	}
	if !s.owner() || r.Context().Err() != nil {
		return nil, noAccess
	}
	ctx, release := s.agentContext(s.ctx, id)
	ctx, stop := context.WithTimeout(ctx, 10*time.Minute)
	cancel := func() { stop(); release() }
	f := &connectorFlow{id: randomID(), state: randomID(), verifier: oauth2.GenerateVerifier(), server: id,
		status: "pending", manual: isManual, revision: str(cfg, "updated_at"), ctx: ctx, cancel: cancel,
		grant: connectorGrant{Configuration: client, Server: str(cfg, "url"), Issuer: issuer, Resource: resource}}
	f.expires, _ = ctx.Deadline()
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(f.verifier)}
	if resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", resource))
	}
	switch {
	case app.category == "Google":
		opts = append(
			opts,
			oauth2.AccessTypeOffline,
			oauth2.SetAuthURLParam("prompt", "select_account consent"),
			oauth2.SetAuthURLParam("include_granted_scopes", "false"),
		)
	case app.id == "dropbox":
		opts = append(opts, oauth2.SetAuthURLParam("token_access_type", "offline"))
	case app.id == "slack":
		opts = append(opts, oauth2.SetAuthURLParam("scope", strings.Join(client.Scopes, ",")))
	}
	f.link = client.AuthCodeURL(f.state, opts...)
	a := &s.mcpAuth
	a.Lock()
	if a.flows == nil {
		a.flows = map[string]*connectorFlow{}
	}
	for key, existing := range a.flows {
		if time.Now().After(existing.expires.Add(2 * time.Minute)) {
			delete(a.flows, key)
			continue
		}
		if existing.server == id {
			existing.finish("cancelled", "该授权已被新的登录请求替换")
		}
	}
	if len(a.flows) >= 64 {
		a.Unlock()
		cancel()
		return nil, errors.New("授权请求较多，请稍后再试")
	}
	a.flows[f.id] = f
	a.Unlock()
	var callback *http.Server
	if listener != nil {
		l := listener
		listener = nil
		callback = &http.Server{
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      45 * time.Second,
			IdleTimeout:       10 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		callback.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			if req.Method != "GET" || req.URL.Path != loginCallback || req.Host != authority ||
				len(req.URL.RawQuery) > 16<<10 {
				http.NotFound(w, req)
				return
			}
			if e := s.completeConnectorLogin(f, req.URL.Query(), false); e != nil {
				http.Error(w, "授权未完成。请返回 BQTrain 检查连接状态。", 400)
				return
			}
			fmt.Fprint(w, "登录成功，可以关闭此页面并返回 BQTrain。")
		})
		s.wg.Go(func() { _ = callback.Serve(l) })
	}
	s.wg.Go(func() {
		<-ctx.Done()
		f.finish("cancelled", "授权已取消或过期")
		if callback != nil {
			deadline, end := context.WithTimeout(context.Background(), 3*time.Second)
			defer end()
			if callback.Shutdown(deadline) != nil {
				callback.Close()
			}
		}
	})
	return f.snapshot(), nil
}

func (s *Service) completeConnectorLogin(f *connectorFlow, q url.Values, manual bool) error {
	f.Lock()
	if f.status != "pending" || f.manual != manual || !manual && (len(q["state"]) != 1 || q.Get("state") != f.state) ||
		f.ctx.Err() != nil {
		f.Unlock()
		return noAccess
	}
	grant, verifier := f.grant, f.verifier
	f.status = "exchanging"
	f.Unlock()
	failed := func(msg string) error { f.finish("failed", msg); return errors.New(msg) }
	if q.Get("error") != "" {
		return failed("用户取消或授权机构拒绝了登录请求")
	}
	if issuer := q.Get("iss"); issuer != "" && issuer != grant.Issuer {
		return failed("回调发行方不匹配")
	}
	code := strings.TrimSpace(q.Get("code"))
	if len(q["code"]) != 1 || code == "" || !validOAuthValue(code) {
		return failed("未收到有效的授权码")
	}
	if !s.owner() {
		return failed("当前账户已退出")
	}
	cfg, e := connector(s.db, f.server)
	if e != nil || cfg["updated_at"] != f.revision {
		return failed("登录期间连接配置已改变，请重新登录")
	}
	opts := []oauth2.AuthCodeOption{oauth2.VerifierOption(verifier)}
	if grant.Resource != "" {
		opts = append(opts, oauth2.SetAuthURLParam("resource", grant.Resource))
	}
	ctx, cancel := context.WithTimeout(
		context.WithValue(f.ctx, oauth2.HTTPClient, oauthTransport(grant.Server)),
		30*time.Second,
	)
	defer cancel()
	grant.Token, e = grant.Configuration.Exchange(ctx, code, opts...)
	if e != nil || !validOAuthToken(grant.Token) {
		return failed("授权码交换失败，请检查回调地址和客户端凭据")
	}
	if e = s.commitGrant(ctx, f.server, f.revision, &grant, true); e != nil {
		return failed("未保存授权，账户、连接状态或配置已改变")
	}
	f.finish("connected", "")
	s.revoke(f.server)
	return nil
}
func validOAuthToken(token *oauth2.Token) bool {
	return token != nil && token.Valid() && strings.EqualFold(token.Type(), "Bearer") &&
		len(token.AccessToken) <= 64<<10 &&
		!strings.ContainsAny(token.AccessToken, "\x00\r\n")
}
func (s *Service) commitGrant(ctx context.Context, id, stamp string, grant *connectorGrant, signin bool) error {
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	cfg, e := connector(tx, id)
	if e != nil || cfg["use_oauth"] != true || cfg["updated_at"] != stamp || cfg["url"] != grant.Server || !s.owner() {
		return noAccess
	}
	if signin {
		cfg["updated_at"], cfg["tools"], cfg["tool_permissions"] = randomID(), []any{}, M{}
		if _, e = tx.Exec("UPDATE bq_connectors SET config=? WHERE id=?", encode(cfg), id); e != nil {
			return e
		}
	}
	if _, e = s.secret(tx, oauthGrantSecret, id, encode(grant)); e != nil {
		return e
	}
	return tx.Commit()
}

func (s *Service) savedGrant(id string) (*connectorGrant, error) {
	raw, e := s.secret(s.db, oauthGrantSecret, id, "")
	if e != nil {
		return nil, invalidCredential
	}
	if raw == "" {
		return nil, signInRequired
	}
	var grant connectorGrant
	if json.Unmarshal([]byte(raw), &grant) != nil || grant.Token == nil || grant.Configuration == nil ||
		!safeOAuthEndpoint(grant.Server, grant.Configuration.Endpoint.TokenURL) {
		return nil, invalidCredential
	}
	return &grant, nil
}
func (s *Service) authorizeConnector(ctx context.Context, cfg, h M) (M, error) {
	if cfg["use_oauth"] != true {
		return h, nil
	}
	// Never hold a workspace transaction over a refresh. Re-read the grant after
	// taking the refresh lock, since some issuers rotate refresh tokens.
	id, stamp := str(cfg, "id"), str(cfg, "updated_at")
	s.mcpAuth.renew.Lock()
	defer s.mcpAuth.renew.Unlock()
	if !s.owner() || ctx.Err() != nil {
		return nil, noAccess
	}
	current, e := connector(s.db, id)
	if e != nil || current["updated_at"] != stamp {
		return nil, noAccess
	}
	grant, e := s.savedGrant(id)
	if e != nil {
		return nil, e
	}
	if grant.Server != str(cfg, "url") {
		return nil, noAccess
	}
	if !validOAuthToken(grant.Token) {
		if grant.Token.RefreshToken == "" {
			return nil, signInRequired
		}
		ctx, cancel := context.WithTimeout(
			context.WithValue(ctx, oauth2.HTTPClient, oauthTransport(grant.Server)),
			25*time.Second,
		)
		defer cancel()
		token, e := grant.Configuration.TokenSource(ctx, grant.Token).Token()
		if e != nil || !validOAuthToken(token) {
			return nil, signInRequired
		}
		grant.Token = token
		if e = s.commitGrant(ctx, id, stamp, grant, false); e != nil {
			return nil, e
		}
	}
	if h == nil {
		h = M{}
	}
	h["Authorization"] = "Bearer " + grant.Token.AccessToken
	return h, nil
}
func (s *Service) connectorAuthState() ([]M, error) {
	items, e := rows(s.db, "SELECT id FROM bq_connectors WHERE json_extract(config,'$.use_oauth')=1 ORDER BY id")
	if e != nil {
		return nil, e
	}
	out := []M{}
	for _, v := range items {
		id := str(v, "id")
		row := M{"server_id": id, "state": "signed_out"}
		if grant, err := s.savedGrant(id); err == nil {
			row["state"] = "signed_in"
			if !validOAuthToken(grant.Token) && grant.Token.RefreshToken == "" {
				row["state"] = "expired"
			}
			if !grant.Token.Expiry.IsZero() {
				row["expires_at"] = grant.Token.Expiry.UnixMilli()
			}
			row["issuer"] = grant.Issuer
			row["scopes"] = grant.Configuration.Scopes
		}
		out = append(out, row)
	}
	return out, nil
}
func (s *Service) connectorSignOut(r *http.Request, id string, m M) (M, error) {
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	cfg, e := connector(tx, id)
	if e != nil || cfg["use_oauth"] != true ||
		str(m, "if_updated_at") != "" && str(m, "if_updated_at") != str(cfg, "updated_at") {
		return nil, noAccess
	}
	if _, e = tx.Exec("DELETE FROM credential_secrets WHERE scope_id=? AND credential_kind=?", id, oauthGrantSecret); e != nil {
		return nil, e
	}
	cfg["tools"], cfg["tool_permissions"], cfg["updated_at"] = []any{}, M{}, randomID()
	if _, e = tx.Exec("UPDATE bq_connectors SET config=? WHERE id=?", encode(cfg), id); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke(id)
	return M{"ok": true}, nil
}

func (s *Service) loginRoute(r *http.Request, path string, m M) (any, error) {
	a := &s.mcpAuth
	if path == "oauth/pending" && r.Method == "GET" {
		a.Lock()
		defer a.Unlock()
		pending := []M{}
		for _, key := range slices.Sorted(maps.Keys(a.flows)) {
			item := a.flows[key].snapshot()
			if item["status"] == "pending" {
				pending = append(pending, item)
			}
		}
		return pending, nil
	}
	id, tail, _ := strings.Cut(strings.TrimPrefix(path, "oauth/flows/"), "/")
	if path == "oauth/complete" {
		id = str(m, "flow_id")
		tail = "complete"
	}
	a.Lock()
	f := a.flows[id]
	a.Unlock()
	if f == nil || !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	switch {
	case tail == "" && r.Method == "GET":
	case tail == "" && r.Method == "DELETE":
		f.finish("cancelled", "授权已取消")
	case tail == "dropbox-code" && r.Method == "POST":
		if e := s.completeConnectorLogin(f, url.Values{"code": []string{str(m, "code")}}, true); e != nil {
			return nil, e
		}
	case tail == "complete" && r.Method == "POST":
		uri, e := url.Parse(str(m, "redirect_url"))
		if e != nil || uri == nil || uri.User != nil || uri.Fragment != "" {
			return nil, invalidServer
		}
		query := uri.Query()
		uri.RawQuery = ""
		if uri.String() != f.snapshot()["redirect_uri"] {
			return nil, noAccess
		}
		if e = s.completeConnectorLogin(f, query, false); e != nil {
			return nil, e
		}
	default:
		return nil, noAccess
	}
	return f.snapshot(), nil
}
