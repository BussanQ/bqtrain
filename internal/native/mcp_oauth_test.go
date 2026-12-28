package native

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

func TestConnectorLogin(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var expected atomic.Value
	var exchanges, refreshes, served atomic.Int32
	var origin string
	mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource/mcp":
			respond(w, 200, M{"resource": origin + "/mcp", "authorization_servers": []string{origin}})
		case "/.well-known/oauth-authorization-server":
			respond(
				w,
				200,
				M{
					"issuer":                           origin,
					"authorization_endpoint":           origin + "/signin",
					"registration_endpoint":            origin + "/register",
					"token_endpoint":                   origin + "/token",
					"code_challenge_methods_supported": []string{"S256"},
				},
			)
		case "/register":
			var v M
			if json.NewDecoder(r.Body).Decode(&v) != nil || len(list(v["redirect_uris"])) != 1 ||
				v["token_endpoint_auth_method"] != "none" {
				t.Error("missing dynamic client")
			}
			respond(w, 201, M{"client_id": "fixture"})
		case "/token":
			if r.FormValue("client_id") != "fixture" {
				t.Error("bad client id")
			}
			if r.FormValue("grant_type") == "refresh_token" {
				if r.FormValue("refresh_token") != "refresh-marker" {
					t.Error("invalid refresh")
				}
				refreshes.Add(1)
				respond(
					w,
					200,
					M{
						"access_token":  "rotated-marker",
						"refresh_token": "refresh-next",
						"token_type":    "Bearer",
						"expires_in":    7200,
					},
				)
				return
			}
			exchanges.Add(1)
			if expected.Load() != oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) ||
				r.FormValue("code") != "test-code" ||
				r.FormValue("resource") != origin+"/mcp" {
				t.Error("invalid OAuth exchange")
			}
			respond(
				w,
				200,
				M{
					"access_token":  "secret-marker",
					"refresh_token": "refresh-marker",
					"token_type":    "Bearer",
					"expires_in":    3600,
				},
			)
		case "/mcp":
			if r.Header.Get("Authorization") != "Bearer secret-marker" {
				t.Error("missing access token")
			}
			served.Add(1)
			var req M
			json.NewDecoder(r.Body).Decode(&req)
			respond(w, 200, mcpResult(req))
		default:
			http.NotFound(w, r)
		}
	}))
	defer mcp.Close()
	origin = mcp.URL
	server := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{"url": origin + "/mcp", "display_name": "OAuth fixture", "is_enabled": true, "use_oauth": true},
		200,
	)
	id := str(server, "id")
	base := connectorsRoute + id
	if report := agentAPI(t, s, "POST", base+"/refresh", M{}, 200); report["sign_in_required"] != true {
		t.Fatal(report)
	}
	start := func() (M, string, url.Values) {
		flow := agentAPI(t, s, "POST", base+"/oauth/start", M{}, 200)
		uri, e := url.Parse(str(flow, "authorization_url"))
		if e != nil {
			t.Fatal(e)
		}
		values := uri.Query()
		expected.Store(values.Get("code_challenge"))
		if values.Get("state") == "" || values.Get("code_challenge_method") != "S256" ||
			values.Get("resource") != origin+"/mcp" ||
			!strings.HasPrefix(values.Get("redirect_uri"), "http://127.0.0.1:") {
			t.Fatal("invalid auth request")
		}
		return flow, connectorsRoute + "oauth/flows/" + str(flow, "flow_id"), values
	}
	flow, path, auth := start()
	send := func(state string, status int) {
		cb := auth.Get("redirect_uri") + "?code=test-code&state=" + state
		response, e := http.Get(cb)
		if e != nil {
			t.Fatal(e)
		}
		response.Body.Close()
		if response.StatusCode != status {
			t.Fatal(response.StatusCode)
		}
	}
	send("stale", 400)
	if exchanges.Load() != 0 {
		t.Fatal("cross-session callback")
	}
	send(auth.Get("state"), 200)
	out := agentAPI(t, s, "GET", path, nil, 200)
	if out["status"] != "connected" || out["authorization_url"] != nil || exchanges.Load() != 1 {
		t.Fatal(out)
	}
	agentAPI(
		t,
		s,
		"POST",
		connectorsRoute+"oauth/complete",
		M{
			"flow_id":      flow["flow_id"],
			"redirect_url": auth.Get("redirect_uri") + "?code=test-code&state=" + auth.Get("state"),
		},
		400,
	)
	if exchanges.Load() != 1 {
		t.Fatal("replayed callback")
	}
	report := agentAPI(t, s, "POST", base+"/refresh", M{}, 200)
	if report["ok"] != true || served.Load() == 0 {
		t.Fatal(report)
	}
	pub := agentAPI(t, s, "GET", base, nil, 200)
	if strings.Contains(encode(pub)+encode(report)+encode(out), "marker") {
		t.Fatal("token exposed")
	}
	state, e := s.connectorAuthState()
	if e != nil || len(state) != 1 || state[0]["state"] != "signed_in" {
		t.Fatal(state, e)
	}
	grant, e := s.savedGrant(id)
	if e != nil {
		t.Fatal(e)
	}
	grant.Token.Expiry = time.Now().Add(-time.Minute)
	if e = s.commitGrant(t.Context(), id, str(pub, "updated_at"), grant, false); e != nil {
		t.Fatal(e)
	}
	var callers sync.WaitGroup
	for range 5 {
		callers.Go(func() {
			h, e := s.authorizeConnector(t.Context(), pub, M{})
			if e != nil || str(h, "Authorization") != "Bearer rotated-marker" {
				t.Error("refresh", e)
			}
		})
	}
	callers.Wait()
	if refreshes.Load() != 1 {
		t.Fatal("overlapping refreshes")
	}
	agentAPI(t, s, "POST", base+"/oauth/sign-out", M{}, 200)
	if _, e := s.savedGrant(id); e != signInRequired {
		t.Fatal("credentials retained")
	}
	if e = s.commitGrant(t.Context(), id, str(pub, "updated_at"), grant, false); e == nil {
		t.Fatal("stale in-flight refresh was published")
	}
	_, path, _ = start()
	agentAPI(t, s, "DELETE", path, nil, 200)
	if result := agentAPI(t, s, "GET", path, nil, 200); result["status"] != "cancelled" {
		t.Fatal(result)
	}
}

func TestConnectorGoogleClients(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	first := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{
			"display_name":        "gmail",
			"url":                 knownConnector("gmail").target,
			"connector_id":        "gmail",
			"use_oauth":           true,
			"oauth_client_id":     "previous",
			"oauth_client_secret": "old-fixture",
		},
		200,
	)
	source := M{"id": first["id"], "if_updated_at": first["updated_at"]}
	cfg := M{
		"display_name":         "docs",
		"url":                  knownConnector("google-docs").target,
		"connector_id":         "google-docs",
		"use_oauth":            true,
		"google_client_source": source,
	}
	second := agentAPI(t, s, "POST", connectorsRoute, cfg, 200)
	if second["oauth_client_id"] != "previous" || strings.Contains(encode(second), "old-fixture") {
		t.Fatal(second)
	}
	if secret, e := s.secret(s.db, oauthClientSecret, str(second, "id"), ""); e != nil || secret != "old-fixture" {
		t.Fatal("failed to reuse desktop credentials")
	}
	agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{"url": "https://example.invalid", "display_name": "custom", "use_oauth": true, "google_client_source": source},
		400,
	)
	target := M{"id": second["id"], "if_updated_at": "wrong"}
	update := M{
		"confirmed":          true,
		"previous_client_id": "previous",
		"client_id":          "new",
		"client_secret":      "new-fixture",
		"targets":            []M{source, target},
	}
	agentAPI(t, s, "PUT", connectorsRoute+"google-client", update, 400)
	if secret, _ := s.secret(s.db, oauthClientSecret, str(first, "id"), ""); secret != "old-fixture" {
		t.Fatal("partial replacement")
	}
	target["if_updated_at"] = second["updated_at"]
	if num(agentAPI(t, s, "PUT", connectorsRoute+"google-client", update, 200), "updated") != 2 {
		t.Fatal("update count")
	}
	for _, row := range []M{first, second} {
		id := str(row, "id")
		if secret, _ := s.secret(s.db, oauthClientSecret, id, ""); secret != "new-fixture" {
			t.Fatal("wrong client")
		}
		got := agentAPI(t, s, "GET", connectorsRoute+id, nil, 200)
		if got["oauth_client_id"] != "new" || got["updated_at"] == row["updated_at"] ||
			strings.Contains(encode(got), "new-fixture") {
			t.Fatal(got)
		}
	}
	agentAPI(t, s, "POST", connectorsRoute, cfg, 400)
}
