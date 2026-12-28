package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	webview "bqtrain/internal/browse"
)

// Public authorization metadata may point at another public issuer. It
// must not turn a configured service into a proxy for internal endpoints.
// A deliberately configured loopback server may use its own origin.
var authorizationClient = &http.Client{
	Timeout: 25 * time.Second,
	Transport: &http.Transport{
		DialContext:       webview.DialPublic,
		ForceAttemptHTTP2: true, TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 64 << 10,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func localAuthorization(raw string) bool {
	u, e := webview.Address(raw)
	return e == nil && (u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback())
}
func oauthTransport(server string) *http.Client {
	if localAuthorization(server) {
		return providerClient
	}
	return authorizationClient
}
func oauthOrigin(raw string) string {
	u, e := webview.Address(raw)
	if e != nil {
		return ""
	}
	return u.Scheme + "://" + strings.ToLower(u.Host)
}
func safeOAuthEndpoint(server, raw string) bool {
	u, e := webview.Address(raw)
	if e != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	if localAuthorization(server) {
		return oauthOrigin(raw) == oauthOrigin(server)
	}
	return u.Scheme == "https" && !localAuthorization(raw)
}

func oauthDocument(ctx context.Context, server, endpoint string, body M) (M, int, error) {
	if !safeOAuthEndpoint(server, endpoint) {
		return nil, 0, errors.New("授权端点不是受信任的 HTTPS 地址")
	}
	var reader io.Reader
	method := "GET"
	if body != nil {
		method = "POST"
		reader = strings.NewReader(encode(body))
	}
	req, e := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if e != nil {
		return nil, 0, invalidServer
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, e := oauthTransport(server).Do(req)
	if e != nil {
		return nil, 0, errors.New("无法访问授权服务，请检查地址和网络连接")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, res.StatusCode, errors.New("授权服务未返回有效的元数据")
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 1<<20+1))
	var doc M
	if e != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &doc) != nil || doc == nil {
		return nil, res.StatusCode, errors.New("授权元数据无效或过大")
	}
	return doc, res.StatusCode, nil
}

func resourceIssuer(ctx context.Context, server string) (string, string, error) {
	u, e := webview.Address(server)
	if e != nil {
		return "", "", invalidServer
	}
	origin := oauthOrigin(server)
	u.RawQuery = ""
	resource := strings.TrimSuffix(u.String(), "/")
	paths := []string{origin + "/.well-known/oauth-protected-resource"}
	if part := strings.TrimSuffix(u.EscapedPath(), "/"); part != "" {
		paths = append([]string{paths[0] + part}, paths...)
	}
	for _, path := range paths {
		doc, status, e := oauthDocument(ctx, server, path, nil)
		if e != nil {
			if status == 404 || status == 405 || status == 401 || status == 403 {
				continue
			}
			return "", "", e
		}
		uri := str(doc, "resource")
		if !safeOAuthEndpoint(server, uri) || oauthOrigin(uri) != origin ||
			!strings.HasPrefix(resource+"/", strings.TrimSuffix(uri, "/")+"/") {
			return "", "", errors.New("授权元数据中的资源地址与所选服务不符")
		}
		for _, issuer := range list(doc["authorization_servers"]) {
			if name, ok := issuer.(string); ok && safeOAuthEndpoint(server, name) {
				return name, uri, nil
			}
		}
		return "", "", errors.New("服务器未提供受支持的授权机构")
	}
	return origin, resource, nil
}
func issuerMetadata(ctx context.Context, server, issuer string) (M, error) {
	if !safeOAuthEndpoint(server, issuer) {
		return nil, invalidServer
	}
	u, _ := url.Parse(issuer)
	base := oauthOrigin(issuer)
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	candidates := []string{
		base + "/.well-known/oauth-authorization-server" + path,
		base + "/.well-known/openid-configuration" + path,
	}
	if path != "" {
		candidates = append(candidates, base+path+"/.well-known/openid-configuration")
	}
	for _, address := range candidates {
		doc, status, e := oauthDocument(ctx, server, address, nil)
		if e != nil {
			if status == 404 || status == 405 {
				continue
			}
			return nil, e
		}
		if strings.TrimSuffix(str(doc, "issuer"), "/") != strings.TrimSuffix(issuer, "/") {
			return nil, errors.New("授权机构与发现文档不一致")
		}
		if !safeOAuthEndpoint(server, str(doc, "authorization_endpoint")) ||
			!safeOAuthEndpoint(server, str(doc, "token_endpoint")) {
			return nil, invalidServer
		}
		if !slices.Contains(list(doc["code_challenge_methods_supported"]), any("S256")) {
			return nil, errors.New("授权机构未声明支持 PKCE S256")
		}
		return doc, nil
	}
	return nil, errors.New("未找到授权机构元数据，请检查服务器地址或手动填写发行方")
}

// Pinned service endpoints for direct integrations. Other connectors use
// the public OAuth protected-resource and issuer metadata documents.
func connectorOAuth(ctx context.Context, cfg M, secret, redirect string) (*oauth2.Config, string, string, error) {
	server := str(cfg, "url")
	resource := str(cfg, "oauth_resource")
	issuer := str(cfg, "oauth_issuer")
	info := knownConnector(str(cfg, "connector_id"))
	config := &oauth2.Config{
		ClientID:     str(cfg, "oauth_client_id"),
		ClientSecret: secret,
		RedirectURL:  redirect,
		Scopes:       cleanScopes(list(cfg["oauth_scopes"])),
	}
	endpoint := oauth2.Endpoint{AuthStyle: oauth2.AuthStyleInParams}
	var err error
	switch {
	case info.category == "Google":
		issuer = "https://accounts.google.com"
		endpoint.AuthURL = "https://accounts.google.com/o/oauth2/v2/auth"
		endpoint.TokenURL = "https://oauth2.googleapis.com/token"
		config.Scopes = googleGrants(info.id)
	case info.id == "dropbox":
		issuer = "https://www.dropbox.com"
		endpoint.AuthURL = issuer + "/oauth2/authorize"
		endpoint.TokenURL = "https://api.dropboxapi.com/oauth2/token"
		config.Scopes = []string{"files.metadata.read", "files.content.read", "account_info.read"}
	case info.id == "slack":
		issuer = "https://slack.com"
		endpoint.AuthURL = issuer + "/oauth/v2_user/authorize"
		endpoint.TokenURL = issuer + "/api/oauth.v2.user.access"
		config.Scopes = slackGrants(cfg)
		resource = "https://mcp.slack.com"
		if secret != "" {
			endpoint.AuthStyle = oauth2.AuthStyleInHeader
		}
	default:
		implicit := issuer == ""
		if implicit {
			var audience string
			issuer, audience, err = resourceIssuer(ctx, server)
			if err != nil {
				return config, "", "", err
			}
			if resource == "" {
				resource = audience
			}
		} else if resource == "" {
			u, _ := url.Parse(server)
			u.RawQuery = ""
			resource = u.String()
		}
		doc, e := issuerMetadata(ctx, server, issuer)
		if e != nil {
			return config, "", "", e
		}
		endpoint.AuthURL = str(doc, "authorization_endpoint")
		endpoint.TokenURL = str(doc, "token_endpoint")
		if secret != "" {
			trusted := oauthOrigin(issuer) == oauthOrigin(endpoint.TokenURL) &&
				(!implicit || oauthOrigin(issuer) == oauthOrigin(server))
			if info.id == "hubspot" && strings.HasSuffix(oauthOrigin(endpoint.TokenURL), ".hubspot.com") {
				trusted = true
			}
			if !trusted {
				return config, "", "", errors.New("跨站发送客户端密钥前，请手动配置对应的 OAuth 发行方")
			}
		}
		if config.ClientID == "" {
			registration := str(doc, "registration_endpoint")
			if !safeOAuthEndpoint(server, registration) {
				return config, "", "", errors.New("该服务需要预先注册，请填入 OAuth 客户端 ID")
			}
			data := M{
				"client_name":                "BQTrain",
				"redirect_uris":              []string{redirect},
				"response_types":             []string{"code"},
				"grant_types":                []string{"authorization_code", "refresh_token"},
				"token_endpoint_auth_method": "none",
			}
			if len(config.Scopes) > 0 {
				data["scope"] = strings.Join(config.Scopes, " ")
			}
			d, _, e := oauthDocument(ctx, server, registration, data)
			if e != nil {
				return config, "", "", errors.New("动态客户端注册失败，请使用已注册的客户端 ID")
			}
			config.ClientID = str(d, "client_id")
			config.ClientSecret = str(d, "client_secret")
			if config.ClientSecret != "" && oauthOrigin(registration) != oauthOrigin(endpoint.TokenURL) {
				return config, "", "", invalidServer
			}
		}
		methods := list(doc["token_endpoint_auth_methods_supported"])
		if config.ClientSecret != "" && slices.Contains(methods, any("client_secret_basic")) {
			endpoint.AuthStyle = oauth2.AuthStyleInHeader
		}
	}
	if config.ClientID == "" || !validOAuthValue(config.ClientID) || !validOAuthValue(config.ClientSecret) {
		return config, "", "", errors.New("请提供有效的 OAuth 客户端 ID")
	}
	config.Endpoint = endpoint
	return config, issuer, resource, nil
}
