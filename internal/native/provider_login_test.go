package native

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"golang.org/x/oauth2"
)

func TestSubscriptionChatGPT(t *testing.T) {
	s := testService(t)
	signing, e := rsa.GenerateKey(rand.Reader, 2048)
	if e != nil {
		t.Fatal(e)
	}
	jwk := jose.JSONWebKey{Key: &signing.PublicKey, KeyID: "fixture", Algorithm: "RS256", Use: "sig"}
	signer, e := jose.NewSigner(
		jose.SigningKey{Algorithm: jose.RS256, Key: signing},
		(&jose.SignerOptions{}).WithHeader("kid", "fixture"),
	)
	if e != nil {
		t.Fatal(e)
	}
	var challenge, nonce, subject, scope atomic.Value
	subject.Store("fixture-1")
	scope.Store("openid offline_access chatgpt.tokens.use.direct resource.invoke")
	var refreshed, revoked, exchanged, generations atomic.Int32
	s.subscriptions.client = &http.Client{Transport: connectorMock(func(r *http.Request) (int, string, error) {
		if r.URL.Scheme != "https" || r.URL.RawQuery != "" {
			t.Error("unexpected credential destination")
		}
		switch r.URL.String() {
		case planIssuer + "/.well-known/jwks.json":
			return 200, encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{jwk}}), nil
		case planIssuer + "/api/accounts/oauth/token":
			if r.FormValue("client_id") != "oaiapp_fixture" || r.FormValue("resource") != planBase ||
				r.FormValue("client_secret") != "" {
				t.Error("unexpected client")
			}
			if r.FormValue("grant_type") == "refresh_token" {
				if r.FormValue("refresh_token") != "refresh-fixture" {
					t.Error("wrong refresh token")
				}
				refreshed.Add(1)
				return 200, encode(
					M{
						"access_token":  "rotated-fixture",
						"token_type":    "Bearer",
						"refresh_token": "final-fixture",
						"expires_in":    3600,
					},
				), nil
			}
			exchanged.Add(1)
			if r.FormValue("code") != "test-code" ||
				oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge.Load() {
				t.Error("unexpected PKCE exchange")
			}
			claims := M{
				"sub":   subject.Load(),
				"iss":   planIssuer,
				"aud":   "oaiapp_fixture",
				"email": "account@example.invalid",
				"nonce": nonce.Load(),
				"exp":   time.Now().Add(time.Hour).Unix(),
				"iat":   time.Now().Unix(),
			}
			signed, err := signer.Sign([]byte(encode(claims)))
			if err != nil {
				t.Error(err)
				return 500, "", nil
			}
			token, _ := signed.CompactSerialize()
			return 200, encode(
				M{
					"access_token":  "access-fixture",
					"token_type":    "Bearer",
					"expires_in":    3600,
					"refresh_token": "refresh-fixture",
					"id_token":      token,
					"scope":         scope.Load(),
				},
			), nil
		case planIssuer + "/api/accounts/oauth/revoke":
			if r.FormValue("client_id") != "oaiapp_fixture" || r.FormValue("token") != "final-fixture" ||
				r.FormValue("token_type_hint") != "refresh_token" {
				t.Error("revoked wrong grant")
			}
			revoked.Add(1)
			return 200, "", nil
		case planBase + "/models":
			if r.Header.Get("Authorization") != "Bearer access-fixture" {
				t.Error("missing access token")
			}
			return 200, encode(
				M{
					"models": []M{
						{"slug": "sample", "display_name": "Local fixture", "visibility": "list", "context_window": 4096},
						{"slug": "private", "visibility": "hide"},
					},
				},
			), nil
		case planBase + "/responses":
			generations.Add(1)
			var body M
			if json.NewDecoder(r.Body).Decode(&body) != nil || body["store"] != false || body["stream"] != true ||
				body["max_output_tokens"] != nil ||
				body["temperature"] != nil ||
				obj(list(body["input"])[0])["role"] != "developer" {
				t.Error("invalid plan request")
			}
			return 200, "data: " + encode(
				M{"type": "response.output_text.delta", "delta": "hello"},
			) + "\n\ndata: " + encode(
				M{
					"type": "response.completed",
					"response": M{
						"status": "completed",
						"output": []M{{"content": []M{{"type": "output_text", "text": "hello"}}}},
						"usage":  M{"input_tokens": 2, "output_tokens": 1, "total_tokens": 3},
					},
				},
			) + "\n\n", nil
		}
		t.Error("unexpected request")
		return 404, "", nil
	})}
	cfg := agentAPI(t, s, "POST", "providers/", M{"provider_type": "openai_codex", "display_name": "test account"}, 200)
	id := str(cfg, "id")
	path := "providers/" + id
	if cfg["auth_kind"] != "chatgpt_oauth" || cfg["auth_status"] != "disconnected" || cfg["api_type"] != "responses" {
		t.Fatal(cfg)
	}
	agentAPI(t, s, "PUT", path, M{"shared": true}, 400)
	agentAPI(t, s, "PUT", path, M{"base_url": "https://example.invalid"}, 400)
	if _, e = s.externalServer(id, "sample"); e == nil {
		t.Fatal("used signed out provider")
	}
	begin := func(new bool) (string, url.Values) {
		v := agentAPI(t, s, "POST", path+"/oauth/start", M{"method": "browser"}, 200)
		u, e := url.Parse(str(v, "authorization_url"))
		if e != nil {
			t.Fatal(e)
		}
		q := u.Query()
		challenge.Store(q.Get("code_challenge"))
		nonce.Store(q.Get("nonce"))
		if u.Host != "auth.openai.com" || q.Get("state") == "" || q.Get("code_challenge_method") != "S256" ||
			!strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:") ||
			q.Get("resource") != planBase {
			t.Fatal("invalid authorization request")
		}
		if new && (q.Get("client_id") != planRegistration || q.Get("agent_name_hint") != "BQTrain") ||
			!new && (q.Get("client_id") != "oaiapp_fixture" || q.Get("agent_name_hint") != "") {
			t.Fatal("client ID handling")
		}
		return path + "/oauth/flows/" + str(v, "flow_id"), q
	}
	send := func(route string, q url.Values, client string, status int) {
		t.Helper()
		query := url.Values{"state": {q.Get("state")}, "code": {"test-code"}}
		if client != "" {
			query.Set("client_id", client)
		}
		agentAPI(t, s, "POST", route+"/complete", M{"callback_url": q.Get("redirect_uri") + "?" + query.Encode()}, status)
	}
	flow, q := begin(true)
	bad := url.Values{"state": {"stale"}, "redirect_uri": {q.Get("redirect_uri")}}
	send(flow, bad, "oaiapp_fixture", 400)
	if exchanged.Load() != 0 {
		t.Fatal("bad state reached token endpoint")
	}
	send(flow, q, "oaiapp_fixture", 200)
	send(flow, q, "oaiapp_fixture", 400)
	if v := agentAPI(t, s, "GET", flow, nil, 200); v["status"] != "connected" || v["authorization_url"] != nil ||
		exchanged.Load() != 1 {
		t.Fatal(v)
	}
	report := agentAPI(t, s, "POST", path+"/catalog", M{}, 200)
	if num(report, "count") != 1 || num(obj(obj(report["model_info"])["sample"]), "context") != 4096 ||
		strings.Contains(encode(report), "private") {
		t.Fatal(report)
	}
	agentAPI(t, s, "PUT", path, M{"available_models": []string{"another"}}, 400)
	if _, e = s.externalServer(id, "private"); e == nil {
		t.Fatal("used hidden model")
	}
	srv, e := s.externalServer(id, "sample")
	if e != nil {
		t.Fatal(e)
	}
	for _, stream := range []bool{false, true} {
		res, e := srv.external.complete(
			t.Context(),
			M{
				"model":       "sample",
				"messages":    []any{M{"role": "system", "content": "fixture"}, M{"role": "user", "content": "hello"}},
				"max_tokens":  64,
				"temperature": 0.7,
				"stream":      stream,
			},
		)
		if e != nil {
			t.Fatal(e)
		}
		b, e := io.ReadAll(res.Body)
		res.Body.Close()
		if e != nil || !strings.Contains(string(b), "hello") || stream != strings.Contains(string(b), "[DONE]") {
			t.Fatal(string(b), e)
		}
	}
	if generations.Load() != 2 {
		t.Fatal(generations.Load())
	}
	grant, e := s.readProviderGrant(s.db, id, "openai_codex")
	if e != nil {
		t.Fatal(e)
	}
	grant.Token.Expiry = time.Now().Add(-time.Hour)
	if _, e = s.secret(s.db, providerGrantKind, id, encode(grant)); e != nil {
		t.Fatal(e)
	}
	p := agentAPI(t, s, "GET", path, nil, 200)
	if strings.Contains(encode(p), "access-fixture") || strings.Contains(encode(p), "refresh-fixture") {
		t.Fatal("leaked credentials")
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if value, e := s.accountToken(t.Context(), p); e != nil || value != "rotated-fixture" {
				t.Error("unexpected refresh", e)
			}
		})
	}
	wg.Wait()
	if refreshed.Load() != 1 {
		t.Fatal("refresh overlap", refreshed.Load())
	}
	if out := agentAPI(t, s, "DELETE", path+"/oauth", nil, 200); out["revoked"] != true || revoked.Load() != 1 {
		t.Fatal(out)
	}
	if _, e = s.accountToken(t.Context(), p); e == nil {
		t.Fatal("stale grant")
	}
	if active := agentAPI(t, s, "GET", path, nil, 200); active["auth_status"] == "connected" ||
		len(list(active["available_models"])) != 0 {
		t.Fatal(active)
	}
	flow, q = begin(false)
	subject.Store("another")
	send(flow, q, "", 400)
	subject.Store("fixture-1")
	flow, q = begin(false)
	scope.Store("openid")
	send(flow, q, "", 400)
	scope.Store("openid chatgpt.tokens.use.direct")
	flow, q = begin(false)
	nonce.Store("changed")
	send(flow, q, "", 400)
	flow, q = begin(false)
	agentAPI(t, s, "DELETE", flow, nil, 200)
	send(flow, q, "", 400)
	agentAPI(t, s, "DELETE", path, nil, 200)
}
func TestSubscriptionGitHub(t *testing.T) {
	s := testService(t)
	s.subscriptions.client = &http.Client{Transport: connectorMock(func(r *http.Request) (int, string, error) {
		switch r.URL.String() {
		case "https://github.com/login/device/code":
			if r.FormValue("client_id") != "only-fixture" {
				t.Error("wrong application")
			}
			return 200, encode(
				M{
					"device_code":      "device-secret",
					"user_code":        "ABCD-EFGH",
					"verification_uri": "https://github.com/login/device",
					"interval":         1,
					"expires_in":       120,
				},
			), nil
		case "https://github.com/login/oauth/access_token":
			if r.FormValue("device_code") != "device-secret" {
				t.Error("wrong device code")
			}
			return 200, encode(M{"access_token": "gho_example-token", "token_type": "bearer"}), nil
		case "https://api.github.com/user":
			if !strings.EqualFold(r.Header.Get("Authorization"), "Bearer gho_example-token") {
				t.Error("no access token")
			}
			return 200, encode(M{"id": 10, "login": "fake-user"}), nil
		default:
			t.Error("unexpected request")
			return 400, "", nil
		}
	})}
	cfg := M{"provider_type": "github_copilot", "display_name": "test"}
	agentAPI(t, s, "POST", "providers/", cfg, 400)
	cfg["oauth_client_id"] = "only-fixture"
	saved := agentAPI(t, s, "POST", "providers/", cfg, 200)
	base := "providers/" + str(saved, "id")
	flow := agentAPI(t, s, "POST", base+"/github/start", M{}, 200)
	if flow["user_code"] != "ABCD-EFGH" || strings.Contains(encode(flow), "device-secret") {
		t.Fatal(flow)
	}
	path := base + "/github/flows/" + str(flow, "flow_id") + "/poll"
	ctx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	for ctx.Err() == nil {
		view := agentAPI(t, s, "POST", path, M{}, 200)
		if view["status"] == "connected" {
			break
		}
		if view["status"] == "failed" {
			t.Fatal(view)
		}
		time.Sleep(30 * time.Millisecond)
	}
	if ctx.Err() != nil {
		t.Fatal("device grant timed out")
	}
	account := agentAPI(t, s, "GET", base+"/account", nil, 200)
	if account["account"] != "fake-user" || strings.Contains(encode(account), "gho_") {
		t.Fatal("account display")
	}
	p := agentAPI(t, s, "GET", base, nil, 200)
	if got, e := s.accountToken(t.Context(), p); e != nil || got != "gho_example-token" {
		t.Fatal(fmt.Sprint(e))
	}
	agentAPI(t, s, "PUT", base, M{"oauth_client_id": "other"}, 400)
	agentAPI(t, s, "DELETE", base+"/github", nil, 200)
	if _, e := s.accountToken(t.Context(), p); e == nil {
		t.Fatal("access after signout")
	}
}
