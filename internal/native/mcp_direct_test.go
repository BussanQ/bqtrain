package native

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type connectorMock func(*http.Request) (int, string, error)

func (f connectorMock) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body, e := f(r)
	if e != nil {
		return nil, e
	}
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    r,
	}, nil
}

func TestConnectorDirectCatalog(t *testing.T) {
	s := testService(t)
	const token = "9876:test-bot-only"
	var app connectorInfo
	var requests int
	var name string
	var sent M
	var path string
	s.mcpTransport = connectorMock(func(r *http.Request) (int, string, error) {
		requests++
		path = r.URL.EscapedPath()
		if r.URL.Scheme != "https" ||
			!strings.HasPrefix(r.URL.String(), app.target) && r.URL.Hostname() != "content.dropboxapi.com" {
			t.Fatal("unexpected destination")
		}
		var input M
		if r.Body != nil {
			json.NewDecoder(r.Body).Decode(&input)
			r.Body.Close()
		}
		sent = input
		if app.id == "telegram" {
			if r.Header.Get("Authorization") != "" || !strings.HasPrefix(path, "/bot"+token+"/") ||
				input["offset"] != nil {
				t.Fatal("unsafe bot request")
			}
			if strings.HasSuffix(path, "getUpdates") {
				return 200, `{"ok":true,"result":[{"message":{"chat":{"id":-11},"text":"off topic"}},{"message":{"chat":{"id":123},"text":"in scope"}}]}`, nil
			}
			return 200, `{"ok":true,"result":{"id":123}}`, nil
		}
		auth := "Bearer " + token
		if app.id == "discord" {
			auth = "Bot " + token
		}
		if r.Header.Get("Authorization") != auth || strings.Contains(path, token) {
			t.Fatal("unexpected authentication")
		}
		if app.id == "dropbox" && name == "read_file" {
			var value M
			header := r.Header.Get("Dropbox-API-Arg")
			if !strings.Contains(header, "\\u") || json.Unmarshal([]byte(header), &value) != nil ||
				value["path"] != "/读我📋.txt" {
				t.Fatal(header)
			}
			return 200, "test text", nil
		}
		if app.id == "google-drive" && name == "read_file" {
			if r.URL.Query().Get("mimeType") == "text/csv" {
				return 200, "id,enabled\n1,true", nil
			}
			return 200, `{"mimeType":"application/vnd.google-apps.spreadsheet"}`, nil
		}
		if app.id == "google-sheets" && r.Method != "GET" && r.URL.Query().Get("valueInputOption") != "RAW" {
			t.Fatal("formula mode allowed")
		}
		if app.id == "gmail" && name == "get_message" {
			return 200, `{"id":"123","payload":{"mimeType":"text/plain","body":{"data":"YWJj"}}}`, nil
		}
		if app.id == "gmail" && strings.Contains(path, "send") {
			t.Fatal("draft tried to send")
		}
		return 200, `{"ok":true}`, nil
	})
	count, writes := 0, 0
	for _, item := range connectorCatalog {
		app = item
		if !app.native() {
			continue
		}
		header := "Bearer " + token
		if app.token() {
			header = "Bot " + token
		}
		defs := directTools(app.id)
		if len(defs) == 0 {
			t.Fatal(app.id)
		}
		cfg := M{"is_enabled": true, "tools": defs, "connector_id": app.id, "url": app.target}
		name = ""
		h := M{"Authorization": header}
		got, _, e := s.discoverConnector(t.Context(), app.id, app.target, h, false)
		if e != nil || encode(got) != encode(defs) {
			t.Fatal(app.id, e)
		}
		for _, raw := range defs {
			count++
			def := obj(raw)
			name = str(def, "name")
			a := M{}
			for _, arg := range list(obj(def["inputSchema"])["required"]) {
				k := arg.(string)
				a[k] = "123"
				switch k {
				case "path":
					a[k] = "/读我📋.txt"
				case "to":
					a[k] = "example@example.invalid"
				case "range":
					a[k] = "表格一!A1:B2"
				case "values":
					a[k] = []any{[]any{float64(42), true, nil, "=A1*3"}}
				}
			}
			if name == "search_files" && app.id == "dropbox" {
				a["query"] = "hello"
			}
			before := requests
			result, e := s.callConnector(t.Context(), cfg, h, name, a)
			if e != nil || requests == before || result["structuredContent"] == nil {
				t.Fatalf("%s %s %v %v", app.id, name, a, e)
			}
			if def["confirm_required"] == true {
				writes++
				if sent == nil || obj(def["annotations"])["readOnlyHint"] != false {
					t.Fatal(name)
				}
			}
			switch {
			case app.id == "telegram" && name == "read_messages":
				if strings.Contains(encode(result), "off topic") || !strings.Contains(encode(result), "in scope") {
					t.Fatal(result)
				}
			case name == "create_draft":
				body, e := base64.RawURLEncoding.DecodeString(str(obj(sent["message"]), "raw"))
				if e != nil || !strings.Contains(string(body), "Subject: 123\r\n") ||
					!strings.HasSuffix(path, "/drafts") {
					t.Fatal(e)
				}
			case name == "get_message":
				if obj(result["structuredContent"])["text"] != "abc" {
					t.Fatal(result)
				}
			case app.id == "google-drive" && name == "read_file":
				if !strings.Contains(encode(result), "id,enabled") {
					t.Fatal(result)
				}
			}
			before = requests
			a["arbitrary_url"] = "https://example.invalid"
			if _, e := s.callConnector(t.Context(), cfg, h, name, a); e == nil || requests != before {
				t.Fatal("unexpected argument accepted")
			}
		}
	}
	if count != 38 || writes != 11 {
		t.Fatalf("covered %d operations and %d changes", count, writes)
	}
}
func TestConnectorDirectGrants(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	calls := 0
	const token = "123:synthetic-bot"
	s.mcpTransport = connectorMock(func(r *http.Request) (int, string, error) {
		calls++
		if strings.HasSuffix(r.URL.Path, "sendMessage") {
			t.Fatal("unexpected message")
		}
		if strings.HasSuffix(r.URL.Path, "getMe") {
			return 200, `{"ok":true,"result":{"id":123}}`, nil
		}
		return 200, `{"ok":true,"result":[]}`, nil
	})
	cfg := M{
		"display_name": "bot",
		"url":          "https://api.telegram.org",
		"connector_id": "telegram",
		"headers":      M{"Authorization": "Bot " + token},
		"is_enabled":   true,
	}
	out := agentAPI(t, s, "POST", connectorsRoute+"test", cfg, 200)
	if num(out, "tool_count") != 3 {
		t.Fatal(out)
	}
	server := agentAPI(t, s, "POST", connectorsRoute, cfg, 200)
	if strings.Contains(encode(server), token) {
		t.Fatal("token exposed")
	}
	id := str(server, "id")
	base := connectorsRoute + id
	agentAPI(t, s, "POST", base+"/refresh", M{}, 200)
	agentAPI(t, s, "PUT", base, M{"tool_permissions": M{"send_message": "allow"}}, 400)
	agentAPI(t, s, "PUT", base, M{"tool_permissions": M{"list_chats": "allow"}}, 200)
	m := M{"mcp_enabled": true, "mcp_server_ids": []any{id}}
	ts, e := desktopTools(s.db, m, true)
	if e != nil || len(ts) != 1 {
		t.Fatal(ts, e)
	}
	for _, tool := range ts {
		if tool.remote != "list_chats" {
			t.Fatal(tool)
		}
		if _, _, e := s.invoke(t.Context(), tool, M{}, nil, 1024); e != nil {
			t.Fatal(e)
		}
		agentAPI(t, s, "POST", base+"/clear-data", M{}, 200)
		if _, _, e := s.invoke(t.Context(), tool, M{}, nil, 1024); e == nil {
			t.Fatal("stale approval usable")
		}
	}
	if calls != 3 {
		t.Fatal(calls)
	}
}
func TestConnectorDirectRefusals(t *testing.T) {
	s := testService(t)
	info := knownConnector("telegram")
	const token = "123:super-secret-marker"
	h := M{"Authorization": "Bot " + token}
	if _, e := s.directClient(t.Context(), info, "https://example.invalid", h); e == nil {
		t.Fatal("url override")
	}
	if _, e := gmailDraft(M{"to": "x@example.invalid", "subject": "ok\r\nBcc: someone", "body": "example"}); e == nil {
		t.Fatal("header injection")
	}
	for _, status := range []int{200, 301, 401, 403, 409, 429, 500, 0} {
		calls := 0
		s.mcpTransport = connectorMock(func(r *http.Request) (int, string, error) {
			calls++
			if status == 0 {
				return 0, "", errors.New(r.URL.String())
			}
			return status, encode(M{"ok": true, "result": token}), nil
		})
		c, e := s.directClient(t.Context(), info, info.target, h)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = c.verify(); e == nil || strings.Contains(e.Error(), token) || calls != 1 {
			t.Fatal("unsafe request failure")
		}
	}
}
func TestConnectorIssuerChange(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	server := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{
			"url":                 "https://example.invalid/mcp",
			"display_name":        "OAuth",
			"use_oauth":           true,
			"oauth_issuer":        "https://login.example.invalid",
			"oauth_client_id":     "client",
			"oauth_client_secret": "secret",
		},
		200,
	)
	id := str(server, "id")
	updated := agentAPI(t, s, "PUT", connectorsRoute+id, M{"oauth_issuer": "https://new.example.invalid"}, 200)
	if val, _ := s.secret(s.db, oauthClientSecret, id, ""); val != "" || updated["has_oauth_client_secret"] != false {
		t.Fatal("client secret followed new issuer")
	}
}
