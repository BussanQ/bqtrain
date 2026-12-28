package native

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"golang.org/x/oauth2"
)

const (
	providerIdentityKind = "bq_provider_registration"
	providerGrantKind    = "provider_oauth_grant"
	planIssuer           = "https://auth.openai.com"
	planBase             = "https://api.openai.com/v1"
	planCallback         = "/auth/callback"
	planRegistration     = "dynamic_agent_client"
)

var planScopes = []string{"openid", "profile", "email", "offline_access", "resource.invoke", "chatgpt.tokens.use.direct"}

type subscriptionHub struct {
	sync.Mutex
	flows   map[string]*providerLogin
	refresh sync.Mutex
	client  *http.Client
}
type providerIdentity struct {
	ClientID, Subject, Label string
}
type providerGrant struct {
	Kind, ClientID, Subject string
	Token                   *oauth2.Token
}
type providerLogin struct {
	sync.Mutex
	ctx                                   context.Context
	stop                                  func()
	deadline                              time.Time
	id, provider, stamp, kind, method     string
	state, nonce, verifier                string
	callback, status, link, code, message string
	identity                              providerIdentity
}

func (s *Service) accountClient() *http.Client {
	if c := s.subscriptions.client; c != nil {
		return c
	}
	return authorizationClient
}
func (s *Service) readIdentity(store secretStore, id string) (providerIdentity, error) {
	var ident providerIdentity
	raw, e := s.secret(store, providerIdentityKind, id, "")
	if e != nil || raw != "" && json.Unmarshal([]byte(raw), &ident) != nil {
		return ident, invalidCredential
	}
	return ident, nil
}
func (s *Service) readProviderGrant(store secretStore, id, kind string) (providerGrant, error) {
	var grant providerGrant
	raw, e := s.secret(store, providerGrantKind, id, "")
	if e != nil {
		return grant, invalidCredential
	}
	if raw == "" {
		return grant, signInRequired
	}
	if json.Unmarshal([]byte(raw), &grant) != nil || grant.Token == nil || grant.ClientID == "" || grant.Kind != kind ||
		grant.Token.AccessToken == "" {
		return grant, invalidCredential
	}
	return grant, nil
}
func providerOffers(p M, model string) bool {
	if p["provider_type"] == "claude_agent" {
		return validClaudeModel(model) &&
			(slices.Contains(list(p["models"]), any(model)) || slices.Contains(list(p["manual_models"]), any(model)))
	}
	return slices.Contains(list(p["models"]), any(model)) || slices.Contains(list(p["available_models"]), any(model))
}
func (f *providerLogin) view() M {
	f.Lock()
	defer f.Unlock()
	v := M{
		"flow_id":    f.id,
		"method":     f.method,
		"status":     f.status,
		"message":    f.message,
		"expires_at": f.deadline.UnixMilli(),
		"interval":   2,
	}
	if f.status == "pending" {
		if f.method == "browser" {
			v["authorization_url"] = f.link
			v["redirect_uri"] = f.callback
		} else {
			v["user_code"], v["verification_uri"] = f.code, f.link
		}
	}
	return v
}
func (f *providerLogin) finish(status, message string) {
	f.Lock()
	if f.status == "pending" || f.status == "exchanging" {
		f.status, f.message = status, message
		f.code, f.state, f.verifier, f.nonce, f.link = "", "", "", "", ""
	}
	f.Unlock()
	f.stop()
}
func (s *Service) providerHostID() (string, error) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	const key = "bq_chatgpt_agent_host"
	if id, ok := s.get(key, nil).(string); ok && strings.HasPrefix(id, "urn:uuid:") {
		return id, nil
	}
	id := "urn:uuid:" + uuid.NewString()
	return id, s.set(key, id)
}
func planConfig(client, callback string) *oauth2.Config {
	return &oauth2.Config{
		ClientID:    client,
		RedirectURL: callback,
		Scopes:      slices.Clone(planScopes),
		Endpoint: oauth2.Endpoint{
			AuthURL: planIssuer + "/api/accounts/authorize", TokenURL: planIssuer + "/api/accounts/oauth/token", AuthStyle: oauth2.AuthStyleInParams},
	}
}
func (s *Service) startProviderLogin(r *http.Request, p, m M) (M, error) {
	id, kind := str(p, "id"), str(p, "provider_type")
	if p["is_enabled"] != true || p["auth_status"] == "connected" {
		return nil, errors.New("请启用此提供商，并在重新登录前退出当前账户")
	}
	identity, e := s.readIdentity(s.db, id)
	if e != nil {
		return nil, e
	}
	life, release := s.agentContext(s.ctx, "provider:"+id)
	ctx, cancel := context.WithTimeout(life, 15*time.Minute)
	f := &providerLogin{
		ctx:      ctx,
		stop:     func() { cancel(); release() },
		identity: identity,
		id:       randomID(),
		provider: id,
		kind:     kind,
		stamp:    str(p, "updated_at"),
		status:   "pending",
	}
	f.deadline, _ = ctx.Deadline()
	started := false
	var listener net.Listener
	defer func() {
		if !started {
			f.stop()
			if listener != nil {
				listener.Close()
			}
		}
	}()
	var device *oauth2.DeviceAuthResponse
	var conf *oauth2.Config
	switch kind {
	case "openai_codex":
		if m["method"] != nil && m["method"] != "browser" {
			return nil, errors.New("请使用 ChatGPT 浏览器登录")
		}
		host, e := s.providerHostID()
		if e != nil {
			return nil, e
		}
		listener, e = net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			return nil, e
		}
		f.method, f.callback = "browser", "http://"+listener.Addr().String()+planCallback
		f.nonce, f.state, f.verifier = randomID(), randomID(), oauth2.GenerateVerifier()
		client := identity.ClientID
		opts := []oauth2.AuthCodeOption{
			oauth2.SetAuthURLParam("ext_agent_host_id", host),
			oauth2.SetAuthURLParam("nonce", f.nonce),
			oauth2.SetAuthURLParam("resource", planBase),
			oauth2.S256ChallengeOption(f.verifier),
		}
		if client == "" {
			client = planRegistration
			opts = append(opts, oauth2.SetAuthURLParam("agent_name_hint", "BQTrain"))
		}
		f.link = planConfig(client, f.callback).AuthCodeURL(f.state, opts...)
	case "github_copilot":
		f.method = "device"
		conf = &oauth2.Config{ClientID: str(p, "oauth_client_id"), Endpoint: oauth2.Endpoint{
			DeviceAuthURL: "https://github.com/login/device/code", TokenURL: "https://github.com/login/oauth/access_token", AuthStyle: oauth2.AuthStyleInParams}}
		if conf.ClientID == "" {
			return nil, errors.New("请先填入 GitHub OAuth 应用客户端 ID")
		}
		device, e = conf.DeviceAuth(context.WithValue(r.Context(), oauth2.HTTPClient, s.accountClient()))
		if e != nil || device.VerificationURI != "https://github.com/login/device" || device.UserCode == "" ||
			device.DeviceCode == "" ||
			len(device.UserCode) > 64 {
			return nil, errors.New("无法申请 GitHub 设备码，请检查应用 ID 和设备授权设置")
		}
		f.link, f.code = device.VerificationURI, device.UserCode
		if !device.Expiry.IsZero() && device.Expiry.Before(f.deadline) {
			f.deadline = device.Expiry
		}
	default:
		return nil, noAccess
	}
	if !s.owner() || ctx.Err() != nil || r.Context().Err() != nil {
		return nil, noAccess
	}
	hub := &s.subscriptions
	hub.Lock()
	if hub.flows == nil {
		hub.flows = map[string]*providerLogin{}
	}
	for key, old := range hub.flows {
		if time.Now().After(old.deadline.Add(time.Minute)) {
			delete(hub.flows, key)
			continue
		}
		if old.provider == id {
			old.finish("cancelled", "授权已被新的登录请求替换")
			delete(hub.flows, key)
		}
	}
	if len(hub.flows) >= 32 {
		hub.Unlock()
		return nil, errors.New("同时进行的登录请求过多")
	}
	hub.flows[f.id] = f
	hub.Unlock()
	var callback *http.Server
	if listener != nil {
		authority := listener.Addr().String()
		callback = &http.Server{
			ReadHeaderTimeout: 5 * time.Second,
			WriteTimeout:      55 * time.Second,
			IdleTimeout:       10 * time.Second,
			MaxHeaderBytes:    16 << 10,
		}
		callback.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
			if req.Host != authority || req.URL.Path != planCallback || req.Method != "GET" ||
				len(req.URL.RawQuery) > 16<<10 {
				http.NotFound(w, req)
				return
			}
			if e := s.completePlanLogin(f, req.URL.Query()); e != nil {
				http.Error(w, "未能完成授权，请返回 BQTrain 查看。", 400)
				return
			}
			fmt.Fprint(w, "已在 BQTrain 登录。可以关闭此页面。")
		})
		s.wg.Go(func() { _ = callback.Serve(listener) })
	} else {
		s.wg.Go(func() { s.pollGitHub(f, conf, device) })
	}
	started = true
	s.wg.Go(func() {
		<-f.ctx.Done()
		f.finish("cancelled", "登录已取消或已过期")
		if callback != nil {
			shutdown, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			if callback.Shutdown(shutdown) != nil {
				callback.Close()
			}
		}
	})
	return f.view(), nil
}

func (s *Service) completePlanLogin(f *providerLogin, q url.Values) error {
	f.Lock()
	if f.kind != "openai_codex" || f.status != "pending" || len(q["state"]) != 1 || q.Get("state") != f.state ||
		f.ctx.Err() != nil {
		f.Unlock()
		return noAccess
	}
	f.status = "exchanging"
	nonce, verifier, identity := f.nonce, f.verifier, f.identity
	f.Unlock()
	fail := func(msg string) error { f.finish("failed", msg); return errors.New(msg) }
	if q.Get("error") != "" {
		return fail("登录被拒绝或当前账户未授权使用 ChatGPT 套餐")
	}
	client := q.Get("client_id")
	if client == "" {
		client = identity.ClientID
	}
	if len(q["client_id"]) > 1 || client == "" || client == planRegistration || !validOAuthValue(client) ||
		identity.ClientID != "" && client != identity.ClientID ||
		q.Get("iss") != "" && q.Get("iss") != planIssuer {
		return fail("授权客户端与账户不匹配")
	}
	if len(q["code"]) != 1 || q.Get("code") == "" || !validOAuthValue(q.Get("code")) || !s.owner() {
		return fail("回调不包含有效授权码或账户已退出")
	}
	ctx, cancel := context.WithTimeout(context.WithValue(f.ctx, oauth2.HTTPClient, s.accountClient()), 45*time.Second)
	defer cancel()
	token, err := planConfig(
		client,
		f.callback,
	).Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier), oauth2.SetAuthURLParam("resource", planBase))
	if err != nil || !validOAuthToken(token) || token.RefreshToken == "" {
		return fail("无法完成授权码交换，请重新登录并同意离线访问")
	}
	if !hasPlanScope(token) {
		return fail("当前账户未授予使用 ChatGPT 套餐的权限")
	}
	raw, _ := token.Extra("id_token").(string)
	keys := oidc.NewRemoteKeySet(ctx, planIssuer+"/.well-known/jwks.json")
	idToken, err := oidc.NewVerifier(planIssuer, keys, &oidc.Config{ClientID: client}).Verify(ctx, raw)
	if err != nil || idToken.Nonce != nonce || nonce == "" || idToken.Subject == "" ||
		identity.Subject != "" && idToken.Subject != identity.Subject {
		return fail("身份验证失败。请使用此连接原来的账户，或另建一个连接")
	}
	var claims struct {
		Email string `json:"email"`
	}
	if idToken.Claims(&claims) != nil || !validOAuthValue(claims.Email) {
		return fail("身份信息无效")
	}
	identity = providerIdentity{client, idToken.Subject, claims.Email}
	return s.activateProvider(ctx, f, identity, token)
}
func hasPlanScope(token *oauth2.Token) bool {
	scope, _ := token.Extra("scope").(string)
	return slices.Contains(strings.Fields(scope), "chatgpt.tokens.use.direct")
}

func (s *Service) pollGitHub(f *providerLogin, client *oauth2.Config, device *oauth2.DeviceAuthResponse) {
	ctx, stop := context.WithDeadline(context.WithValue(f.ctx, oauth2.HTTPClient, s.accountClient()), f.deadline)
	defer stop()
	token, e := client.DeviceAccessToken(ctx, device)
	if e != nil || !validOAuthToken(token) ||
		!strings.HasPrefix(token.AccessToken, "gho_") && !strings.HasPrefix(token.AccessToken, "ghu_") {
		f.finish("failed", "GitHub 未授予有效的用户凭据，请检查应用、账户与授权时限")
		return
	}
	f.Lock()
	if f.status != "pending" || ctx.Err() != nil {
		f.Unlock()
		return
	}
	f.status = "exchanging"
	f.Unlock()
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/user", nil)
	token.SetAuthHeader(req)
	req.Header.Set("Accept", "application/vnd.github+json")
	res, e := s.accountClient().Do(req)
	if e != nil {
		f.finish("failed", "无法验证 GitHub 用户")
		return
	}
	defer res.Body.Close()
	var user struct {
		ID    int64  `json:"id"`
		Login string `json:"login"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&user) != nil || user.ID <= 0 ||
		user.Login == "" ||
		len(user.Login) > 128 ||
		strings.Contains(user.Login, token.AccessToken) {
		f.finish("failed", "无法验证 GitHub 授权身份")
		return
	}
	_ = s.activateProvider(ctx, f, providerIdentity{client.ClientID, fmt.Sprint(user.ID), user.Login}, token)
}

func (s *Service) activateProvider(
	ctx context.Context,
	f *providerLogin,
	identity providerIdentity,
	token *oauth2.Token,
) error {
	finish := func() error {
		tx, e := s.db.BeginTx(ctx, nil)
		if e != nil {
			return e
		}
		defer tx.Rollback()
		p, e := providerByID(tx, f.provider)
		if e != nil || !s.owner() || p["updated_at"] != f.stamp || p["provider_type"] != f.kind ||
			p["is_enabled"] != true {
			return noAccess
		}
		if _, e = s.secret(tx, providerIdentityKind, f.provider, encode(identity)); e != nil {
			return e
		}
		grant := providerGrant{f.kind, identity.ClientID, identity.Subject, token}
		if _, e = s.secret(tx, providerGrantKind, f.provider, encode(grant)); e != nil {
			return e
		}
		if e = resetProviderCatalog(tx, f.provider); e != nil {
			return e
		}
		return tx.Commit()
	}
	if e := finish(); e != nil {
		f.finish("failed", "连接配置已更改，未保存此授权")
		return e
	}
	f.finish("connected", "登录成功，请同步可用模型")
	s.revoke("provider:" + f.provider)
	return nil
}
func resetProviderCatalog(tx *sql.Tx, id string) error {
	_, err := tx.Exec(
		"UPDATE llm_providers SET models_json='[]',manual_models_json='[]',available_models_json='[]',bq_model_card_json='{}',updated_at=? WHERE id=?",
		time.Now().UTC().Format(time.RFC3339Nano),
		id,
	)
	return err
}
