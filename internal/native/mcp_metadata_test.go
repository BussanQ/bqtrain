package native

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestConnectorImage(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var imageData bytes.Buffer
	if e := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 8, 8))); e != nil {
		t.Fatal(e)
	}
	b64 := base64.StdEncoding.EncodeToString(imageData.Bytes())
	data := "data:image/png;base64," + b64
	var calls atomic.Int32
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("missing JSON")
			return
		}
		result := M{}
		switch req["method"] {
		case "initialize":
			result["protocolVersion"] = mcpVersion
		case "tools/list":
			result["tools"] = []M{
				{
					"name":        "image",
					"inputSchema": toolParameters(M{"bytes": M{"type": "string"}}, "bytes"),
					"annotations": M{"readOnlyHint": true},
				},
			}
		case "tools/call":
			calls.Add(1)
			if obj(obj(req["params"])["arguments"])["bytes"] != b64 {
				t.Error("unexpected attachment")
			}
			result["content"] = []M{{"type": "text", "text": "ok"}}
		}
		respond(w, 200, M{"jsonrpc": "2.0", "id": req["id"], "result": result})
	}))
	defer host.Close()
	server := agentAPI(
		t,
		s,
		"POST",
		connectorsRoute,
		M{
			"display_name":         "image",
			"url":                  host.URL,
			"is_enabled":           true,
			"image_input_mappings": []M{{"tool": "image", "field": "bytes", "encoding": "base64"}},
		},
		200,
	)
	id := str(server, "id")
	base := connectorsRoute + id
	agentAPI(t, s, "POST", base+"/refresh", M{}, 200)
	agentAPI(t, s, "PUT", base, M{"tool_permissions": M{"image": "allow"}}, 200)
	part := M{"type": "image_url", "image_url": M{"url": data}}
	turn := M{"role": "user", "content": []any{part}}
	p := M{"mcp_enabled": true, "mcp_server_ids": []any{id}, "messages": []any{turn}}
	for _, messages := range [][]any{nil, {turn, M{"role": "user", "content": "another message"}}, {M{"role": "user", "content": []any{part, part}}}, {M{"role": "user", "content": []any{M{"type": "image_url", "image_url": M{"url": "file:///not-allowed"}}}}}} {
		p["messages"] = messages
		if _, e := desktopTools(s.db, p, false); e == nil {
			t.Fatal("wrong attachment source")
		}
	}
	p["messages"] = []any{turn}
	if _, e := desktopTools(s.db, p, true); e == nil {
		t.Fatal("background attachment grant")
	}
	tools, e := desktopTools(s.db, p, false)
	if e != nil || len(tools) != 1 {
		t.Fatal(e)
	}
	for _, tool := range tools {
		a := M{"bytes": "attached_image"}
		if tool.allow || !tool.accepts(a) || tool.accepts(M{"bytes": "some-file"}) ||
			strings.Contains(encode(tool.schema), b64) {
			t.Fatal("invalid mapping policy")
		}
		output, _, e := s.invoke(t.Context(), tool, a, nil, 2048)
		if e != nil || !strings.Contains(output, "ok") || a["bytes"] != "attached_image" || calls.Load() != 1 {
			t.Fatal(output, e)
		}
	}
	agentAPI(
		t,
		s,
		"PUT",
		base,
		M{"image_input_mappings": []M{{"tool": "image", "field": "not_present", "encoding": "base64"}}},
		400,
	)
	agentAPI(
		t,
		s,
		"PUT",
		base,
		M{"image_input_mappings": []M{{"tool": "image", "field": "bytes", "encoding": "file"}}},
		400,
	)
}
func TestConnectorHints(t *testing.T) {
	r := connectorDefinition(
		M{
			"_meta":       M{"ui": M{"resourceUri": "https://example.invalid", "visibility": []any{"app"}}},
			"annotations": M{"destructiveHint": true, "unexpected": "something"},
		},
	)
	if r["ui_uri"] != nil || r["confirm_required"] != true || r["app_only"] != true ||
		obj(r["annotations"])["unexpected"] != nil {
		t.Fatal(r)
	}
	tool := M{"name": "slack_send_message"}
	cfg := M{"connector_id": "slack"}
	if len(scopedConnectorTools(cfg, []any{tool})) != 0 {
		t.Fatal("unexpected scope")
	}
	cfg["slack_permissions"] = []any{"send"}
	if allowed := scopedConnectorTools(cfg, []any{tool}); len(allowed) != 1 ||
		obj(allowed[0])["confirm_required"] != true {
		t.Fatal("missing approval")
	}
	if validConnectorArgs(M{"type": "object", "$ref": "file:///not-allowed"}, M{}) {
		t.Fatal("external schema")
	}
}
func TestConnectorAppBoundary(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	data := M{
		"uri":      "ui://demo/page",
		"mimeType": "text/html;profile=mcp-app",
		"blob":     base64.StdEncoding.EncodeToString([]byte("<p>hello</p>")),
	}
	resource := M{"contents": []any{data}}
	if _, e := appMarkup(resource, "ui://another/page"); e == nil {
		t.Fatal("unexpected URI")
	}
	if value, e := appMarkup(resource, "ui://demo/page"); e != nil || value != "<p>hello</p>" {
		t.Fatal(e)
	}
	data["mimeType"] = "text/html"
	if _, e := appMarkup(resource, "ui://demo/page"); e == nil {
		t.Fatal("wrong type")
	}
	id := "bqm-" + randomID()
	agentAPI(t, s, "POST", connectorsRoute+id+"/ui-resource", M{"tool_name": "read"}, 400)
	v := &connectorView{nonce: "one", proposal: M{"id": "7", "method": "tools/call", "params": M{"name": "read"}}}
	if _, e := s.answerApp(t.Context(), M{}, v, M{"approved": true, "request_id": "wrong"}); e == nil {
		t.Fatal("wrong nonce")
	}
	if r, e := s.answerApp(t.Context(), M{}, v, M{"approved": false, "request_id": "one"}); e != nil ||
		r["error"] == nil {
		t.Fatal(r, e)
	}
	if _, e := s.answerApp(t.Context(), M{}, v, M{"approved": true, "request_id": "one"}); e == nil {
		t.Fatal("repeat approval")
	}
}
