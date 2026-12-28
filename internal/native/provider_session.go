package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

func (s *Service) providerConnection(ctx context.Context, p M, key string) (connection, error) {
	c := connection{service: s, config: p, key: key}
	kind := str(p, "provider_type")
	app := delegated(kind)
	if app.kind == "" {
		return c, nil
	}
	if s.member != nil || !s.owner() || location(ctx).Remote || validateDelegatedProvider(p, app, nil) != nil ||
		str(p, "id") == "" ||
		key != "" {
		return connection{}, noAccess
	}
	if kind == "claude_agent" {
		if s.developer.claudeDisabled.Load() {
			return connection{}, noAccess
		}
		return c, nil
	}
	token, e := s.accountToken(ctx, p)
	if e != nil {
		return connection{}, e
	}
	c.key = token
	return c, nil
}

func (s *Service) accountToken(ctx context.Context, p M) (string, error) {
	s.subscriptions.refresh.Lock()
	defer s.subscriptions.refresh.Unlock()
	id, kind := str(p, "id"), str(p, "provider_type")
	current, e := providerByID(s.db, id)
	if e != nil || current["updated_at"] != p["updated_at"] || !s.owner() || current["is_enabled"] != true ||
		current["provider_type"] != kind {
		return "", noAccess
	}
	grant, e := s.readProviderGrant(s.db, id, kind)
	if e != nil {
		return "", e
	}
	identity, e := s.readIdentity(s.db, id)
	if e != nil || grant.ClientID != identity.ClientID || grant.Subject != identity.Subject {
		return "", invalidCredential
	}
	if validOAuthToken(grant.Token) {
		return grant.Token.AccessToken, nil
	}
	if kind != "openai_codex" || grant.Token.RefreshToken == "" {
		return "", signInRequired
	}
	next, e := s.renewPlan(ctx, grant)
	if e != nil {
		return "", e
	}
	tx, e := s.db.BeginTx(ctx, nil)
	if e != nil {
		return "", e
	}
	defer tx.Rollback()
	latest, e := providerByID(tx, id)
	if e != nil || latest["updated_at"] != p["updated_at"] || latest["auth_status"] != "connected" || !s.owner() {
		return "", noAccess
	}
	grant.Token = next
	if _, e = s.secret(tx, providerGrantKind, id, encode(grant)); e != nil {
		return "", e
	}
	if e = tx.Commit(); e != nil {
		return "", e
	}
	return grant.Token.AccessToken, nil
}

func (s *Service) planPost(ctx context.Context, op string, data url.Values) (*http.Response, error) {
	if op != "token" && op != "revoke" {
		return nil, noAccess
	}
	req, e := http.NewRequestWithContext(
		ctx,
		"POST",
		planIssuer+"/api/accounts/oauth/"+op,
		strings.NewReader(data.Encode()),
	)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return s.accountClient().Do(req)
}
func (s *Service) renewPlan(ctx context.Context, grant providerGrant) (*oauth2.Token, error) {
	res, e := s.planPost(
		ctx,
		"token",
		url.Values{
			"grant_type":    {"refresh_token"},
			"client_id":     {grant.ClientID},
			"refresh_token": {grant.Token.RefreshToken},
			"resource":      {planBase},
		},
	)
	if e != nil {
		return nil, errors.New("无法刷新账户授权，请检查网络")
	}
	defer res.Body.Close()
	var v struct {
		Access   string `json:"access_token"`
		Refresh  string `json:"refresh_token"`
		ValidFor int    `json:"expires_in"`
		Type     string `json:"token_type"`
		Scope    string `json:"scope"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&v) != nil || v.ValidFor < 1 ||
		v.ValidFor > 365*24*3600 ||
		v.Scope != "" && !slices.Contains(strings.Fields(v.Scope), "chatgpt.tokens.use.direct") {
		return nil, signInRequired
	}
	if v.Refresh == "" {
		v.Refresh = grant.Token.RefreshToken
	}
	t := &oauth2.Token{
		AccessToken:  v.Access,
		RefreshToken: v.Refresh,
		TokenType:    v.Type,
		Expiry:       time.Now().Add(time.Duration(v.ValidFor) * time.Second),
	}
	if !validOAuthToken(t) {
		return nil, signInRequired
	}
	return t, nil
}

func (s *Service) signOutProvider(r *http.Request, p M) (M, error) {
	s.subscriptions.refresh.Lock()
	defer s.subscriptions.refresh.Unlock()
	id := str(p, "id")
	kind := str(p, "provider_type")
	s.revoke("provider:" + id)
	revoked := false
	if kind == "openai_codex" {
		grant, e := s.readProviderGrant(s.db, id, kind)
		if e == nil && grant.Token.RefreshToken != "" {
			res, e := s.planPost(
				r.Context(),
				"revoke",
				url.Values{
					"client_id":       {grant.ClientID},
					"token_type_hint": {"refresh_token"},
					"token":           {grant.Token.RefreshToken},
				},
			)
			if e == nil {
				revoked = res.StatusCode == 200
				res.Body.Close()
			}
		}
	}
	tx, e := s.db.BeginTx(r.Context(), nil)
	if e != nil {
		return nil, e
	}
	defer tx.Rollback()
	active, e := providerByID(tx, id)
	if e != nil || active["updated_at"] != p["updated_at"] {
		return nil, noAccess
	}
	if _, e = tx.Exec("DELETE FROM credential_secrets WHERE credential_kind=? AND scope_id=?", providerGrantKind, id); e != nil {
		return nil, e
	}
	if e = resetProviderCatalog(tx, id); e != nil {
		return nil, e
	}
	if e = tx.Commit(); e != nil {
		return nil, e
	}
	s.revoke("provider:" + id)
	message := "已退出登录"
	if !revoked {
		if kind == "github_copilot" {
			message = "本机已退出。可在 GitHub 的应用设置中撤销该应用的访问权限。"
		} else {
			message = "已清除本机凭据，未确认服务端撤销。请在 ChatGPT 设置中检查该应用的授权。"
		}
	}
	return M{"success": true, "revoked": revoked, "message": message}, nil
}

func (s *Service) providerAction(r *http.Request, path string, m M) (any, error) {
	if !s.owner() || s.member != nil || location(r.Context()).Remote {
		return nil, noAccess
	}
	id, op, _ := strings.Cut(path, "/")
	p, e := providerByID(s.db, id)
	if e != nil {
		return nil, e
	}
	if expected := str(m, "if_updated_at"); expected != "" && expected != str(p, "updated_at") {
		return nil, noAccess
	}
	app := delegated(str(p, "provider_type"))
	if op == "catalog" && r.Method == "POST" {
		return s.syncCatalog(r, p)
	}
	if app.kind == "" || app.kind == "claude_agent" {
		return nil, pass
	}
	root := "oauth"
	if app.kind == "github_copilot" {
		root = "github"
	}
	if op == root && r.Method == "DELETE" {
		return s.signOutProvider(r, p)
	}
	if op == root+"/start" && r.Method == "POST" {
		return s.startProviderLogin(r, p, m)
	}
	if op == "quota" && r.Method == "GET" && app.kind == "github_copilot" {
		ctx, stop := context.WithTimeout(r.Context(), 25*time.Second)
		defer stop()
		c, e := s.providerConnection(ctx, p, "")
		if e != nil {
			return nil, e
		}
		return c.copilotUsage(ctx)
	}
	if op == "account" && r.Method == "GET" {
		if p["auth_status"] != "connected" {
			return nil, signInRequired
		}
		identity, e := s.readIdentity(s.db, id)
		if e != nil {
			return nil, e
		}
		grant, e := s.readProviderGrant(s.db, id, app.kind)
		if e != nil {
			return nil, e
		}
		out := M{
			"account":     identity.Label,
			"can_refresh": grant.Token.RefreshToken != "",
			"expires_at":  grant.Token.Expiry,
		}
		if app.kind == "openai_codex" {
			out["usage_url"] = "https://chatgpt.com/settings/usage"
		} else {
			out["usage_url"] = "https://github.com/settings/billing/usage"
		}
		return out, nil
	}
	if !strings.HasPrefix(op, root+"/flows/") {
		return nil, pass
	}
	code, action, _ := strings.Cut(strings.TrimPrefix(op, root+"/flows/"), "/")
	hub := &s.subscriptions
	hub.Lock()
	f := hub.flows[code]
	hub.Unlock()
	if f == nil || f.provider != id || f.kind != app.kind {
		return nil, noAccess
	}
	switch {
	case r.Method == "GET" && action == "":
	case r.Method == "DELETE" && action == "":
		f.finish("cancelled", "登录已取消")
	case r.Method == "POST" && action == "poll" && f.method == "device":
	case r.Method == "POST" && action == "complete" && f.method == "browser":
		uri, err := url.Parse(str(m, "callback_url"))
		if err != nil || uri.User != nil || uri.Fragment != "" || len(uri.RawQuery) > 16<<10 {
			return nil, noAccess
		}
		q := uri.Query()
		uri.RawQuery = ""
		if uri.String() != f.callback {
			return nil, noAccess
		}
		if err = s.completePlanLogin(f, q); err != nil {
			return nil, err
		}
	default:
		return nil, noAccess
	}
	return f.view(), nil
}
