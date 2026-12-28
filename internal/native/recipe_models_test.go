package native

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"bqtrain/internal/recipe"
)

func TestRecipeModelColumns(t *testing.T) {
	s := testService(t)
	const secret = "mock-model-key"
	t.Setenv("BQ_TEST_MODEL_TOKEN", secret)
	photo := base64.StdEncoding.EncodeToString(mediaFixture(t))
	var corrected atomic.Int32
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		if r.Method == "POST" {
			json.NewDecoder(r.Body).Decode(&req)
		}
		if r.URL.Path == "/check" {
			if r.Header.Get("Authorization") != "" || len(list(req["data"])) != 1 || len(obj(list(req["data"])[0])) != 1 {
				t.Errorf("wrong validation data %.100s", encode(req))
			}
			respond(w, 200, M{"data": []M{{"is_valid": true}}})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("missing environment credential")
		}
		if r.Method == "GET" && r.URL.Path == "/v1/models" {
			respond(w, 200, M{})
			return
		}
		calls.Add(1)
		if req["model"] != "test" || req["api_key_env"] != nil || req["max_parallel_requests"] != nil {
			t.Error("invalid upstream request")
		}
		switch r.URL.Path {
		case "/v1/chat/completions":
			messages := list(req["messages"])
			msg := M{"content": "问候", "reasoning_content": "公开测试字段"}
			switch {
			case obj(obj(req["response_format"])["json_schema"])["schema"] != nil:
				fields := obj(obj(obj(obj(req["response_format"])["json_schema"])["schema"])["properties"])
				if fields["quality"] != nil {
					msg["content"] = encode(M{"quality": M{"score": "3", "reasoning": "准确"}})
				} else if corrected.Add(1) == 1 {
					msg["content"] = "{}"
				} else {
					if len(messages) < 4 {
						t.Error("missing repair turn")
					}
					msg["content"] = encode(M{"summary": "正确"})
				}
			case strings.Contains(encode(messages), "写代码"):
				msg["content"] = "\x60\x60\x60python\nprint('hello')\n\x60\x60\x60"
			case strings.Contains(encode(messages), "识别图像"):
				if !strings.Contains(encode(messages), "data:image/png;base64,") {
					t.Error("missing image")
				}
				msg["content"] = "图像"
			}
			respond(w, 200, M{"choices": []M{{"message": msg}}, "usage": M{"prompt_tokens": 3, "completion_tokens": 5}})
		case "/v1/embeddings":
			if req["input"] != "问候" {
				t.Errorf("bad embedding input %v", req)
			}
			respond(w, 200, M{"data": []M{{"embedding": []float64{0, 1.5, -2}}}})
		case "/v1/images/generations":
			respond(w, 200, M{"data": []M{{"b64_json": photo}}})
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	cfg := recipeProvider(
		mock.URL+"/v1",
		M{
			"name":        "copy",
			"column_type": "expression",
			"expr":        "{{ text__reasoning_content }} / {{ text__trace | length }}",
		},
		M{
			"name":                      "text",
			"column_type":               "llm-text",
			"prompt":                    "测试",
			"with_trace":                "last_message",
			"extract_reasoning_content": true,
		},
		M{"name": "snippet", "column_type": "llm-code", "prompt": "写代码 {{ text }}", "code_lang": "python"},
		M{
			"name":             "syntax",
			"column_type":      "validation",
			"target_columns":   []string{"snippet"},
			"validator_type":   "code",
			"validator_params": M{"code_lang": "python"},
		},
		M{
			"name":        "summary",
			"column_type": "llm-structured",
			"prompt":      "{{ text }}",
			"output_format": M{
				"type":       "object",
				"properties": M{"summary": M{"type": "string"}},
				"required":   []string{"summary"},
			},
		},
		M{
			"name":        "grade",
			"column_type": "llm-judge",
			"prompt":      "{{ summary }}",
			"scores":      []M{{"name": "quality", "options": M{"1": "低", "3": "高"}}},
		},
		M{"name": "vector", "column_type": "embedding", "target_column": "text"},
		M{"name": "image", "column_type": "image", "prompt": "图像"},
		M{
			"name":                "caption",
			"column_type":         "llm-text",
			"prompt":              "识别图像",
			"multi_modal_context": []M{{"modality": "image", "column_name": "image"}},
		},
		M{
			"name":           "tested",
			"column_type":    "validation",
			"target_columns": []string{"text"},
			"validator_type": "remote",
			"validator_params": M{
				"endpoint_url":  mock.URL + "/check",
				"output_schema": M{"type": "object", "required": []string{"data"}},
			},
		},
	)
	provider := cfg["model_providers"].([]M)[0]
	provider["api_key_env"] = "BQ_TEST_MODEL_TOKEN"
	result := recipeRequest(t, s, "POST", "validate", M{"recipe": cfg}, 200)
	if result["valid"] != true || calls.Load() != 0 {
		t.Fatal(result)
	}
	job := recipeStart(t, s, cfg, M{"rows": 1, "run_config": M{"max_conversation_correction_steps": 1}})
	snap := recipeWait(t, s, job, "completed")
	rows := recipeRequest(t, s, "GET", job+"/dataset", nil, 200)
	row := obj(list(rows["dataset"])[0])
	if row["copy"] != "公开测试字段 / 1" || row["caption"] != "图像" || row["text"] != "问候" ||
		row["text__reasoning_content"] != "公开测试字段" ||
		len(list(row["text__trace"])) != 1 ||
		obj(row["summary"])["summary"] != "正确" ||
		obj(obj(row["grade"])["quality"])["score"] != "3" ||
		obj(row["syntax"])["is_valid"] != true ||
		obj(row["tested"])["is_valid"] != true ||
		len(list(row["vector"])) != 3 {
		t.Fatalf("%.1000s", encode(row))
	}
	stats := obj(snap["analysis"])
	seenColumns := map[string]M{}
	for _, v := range list(stats["column_statistics"]) {
		seenColumns[str(obj(v), "column_name")] = obj(v)
	}
	if num(seenColumns["text"], "avg_input_tokens") != 3 || num(seenColumns["summary"], "avg_input_tokens") != 6 ||
		num(seenColumns["summary"], "avg_output_tokens") != 10 ||
		seenColumns["copy"]["avg_input_tokens"] != nil ||
		len(list(stats["validation"])) != 2 {
		t.Fatal(stats)
	}
	usage := obj(obj(snap["model_usage"])["model"])
	if calls.Load() != 8 || num(obj(usage["requests"]), "success") != 8 || num(obj(usage["tokens"]), "input") != 18 {
		t.Fatal(calls.Load(), usage)
	}
	if strings.Contains(encode(snap)+encode(rows), secret) {
		t.Fatal("credential echoed to client")
	}
	provider["endpoint"] = "http://invalid.invalid"
	if recipeRequest(t, s, "POST", "validate", M{"recipe": cfg}, 200)["valid"] != false {
		t.Fatal("accepted plain HTTP")
	}
}

func TestRecipeToolApproval(t *testing.T) {
	s := testService(t)
	var invoked atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req M
		json.NewDecoder(r.Body).Decode(&req)
		switch r.URL.Path {
		case "/models":
			respond(w, 200, M{})
			return
		case "/chat/completions":
			tools := list(req["tools"])
			if len(tools) != 1 || obj(obj(tools[0])["function"])["name"] != "allowed" {
				t.Error("tool allow list ignored")
			}
			msg := M{"content": "收到"}
			if len(list(req["messages"])) == 1 {
				msg = M{
					"tool_calls": []M{
						{
							"id":       "tool-1",
							"type":     "function",
							"function": M{"name": "allowed", "arguments": encode(M{"q": "example"})},
						},
					},
				}
			} else if !strings.Contains(encode(req["messages"]), "tool-result") {
				t.Error("missing tool output")
			}
			respond(w, 200, M{"choices": []M{{"message": msg}}})
			return
		case "/mcp":
			var reply M
			switch req["method"] {
			case "initialize":
				reply = M{"protocolVersion": mcpVersion}
			case "notifications/initialized":
				w.WriteHeader(202)
				return
			case "tools/list":
				reply = M{"tools": []M{
					{
						"name": "allowed",
						"inputSchema": M{
							"type":       "object",
							"required":   []string{"q"},
							"properties": M{"q": M{"type": "string"}},
						},
					},
					{"name": "excluded", "inputSchema": M{"type": "object"}},
				}}
			case "tools/call":
				if obj(req["params"])["name"] != "allowed" {
					t.Error("unknown tool")
				}
				invoked.Add(1)
				reply = M{"content": []M{{"type": "text", "text": "tool-result"}}}
			default:
				t.Errorf("unexpected method %v", req["method"])
				w.WriteHeader(400)
				return
			}
			respond(w, 200, M{"id": req["id"], "jsonrpc": "2.0", "result": reply})
		default:
			t.Error(r.URL)
			w.WriteHeader(404)
		}
	}))
	defer mock.Close()
	cfg := recipeProvider(
		mock.URL,
		M{"name": "answer", "column_type": "llm-text", "prompt": "hello", "tool_alias": "tools"},
	)
	providers := []M{{"provider_type": "streamable_http", "name": "mock", "endpoint": mock.URL + "/mcp"}}
	cfg["mcp_providers"] = providers
	cfg["tool_configs"] = []M{{"tool_alias": "tools", "providers": []string{"mock"}, "allow_tools": []string{"allowed"}}}
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	s.cfg.Tools = true
	seen := recipeRequest(t, s, "POST", "mcp/tools", M{"mcp_providers": providers}, 200)
	if len(list(obj(list(seen["providers"])[0])["tools"])) != 2 {
		t.Fatal(seen)
	}
	for i, decision := range []string{"deny", "allow"} {
		job := recipeStart(t, s, cfg, M{"rows": 1})
		snap := recipeWait(t, s, job, "approval")
		info := obj(list(snap["approvals"])[0])
		if !strings.Contains(str(info, "arguments_text"), "example") || invoked.Load() != 0 {
			t.Fatal(info, invoked.Load())
		}
		recipeRequest(t, s, "POST", job+"/tool-confirm", M{"approval_id": "unknown", "decision": "allow"}, 400)
		m := M{"approval_id": info["approval_id"], "decision": decision}
		recipeRequest(t, s, "POST", job+"/tool-confirm", m, 200)
		recipeRequest(t, s, "POST", job+"/tool-confirm", m, 400)
		end := recipeWait(t, s, job, []string{"error", "completed"}[i])
		if int(invoked.Load()) != i || strings.Contains(encode(end), "example") {
			t.Fatal(end)
		}
	}
}

func TestRecipeEarlyStop(t *testing.T) {
	s := testService(t)
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			fmt.Fprint(w, "{}")
			return
		}
		respond(w, 200, M{"choices": []M{{"message": M{"content": "not-json"}}}})
	}))
	defer mock.Close()
	cfg := recipeProvider(
		mock.URL,
		M{"name": "text", "column_type": "llm-structured", "prompt": "hello", "output_format": M{"type": "object"}},
	)
	job := recipeStart(t, s, cfg, M{"rows": 12, "run_config": M{"shutdown_error_rate": 0.5, "shutdown_error_window": 4}})
	snap := recipeWait(t, s, job, "error")
	if num(obj(snap["progress"]), "failed") != 4 || !strings.Contains(str(snap, "error"), "停止阈值") {
		t.Fatal(snap)
	}
}

func TestRecipeBinaryImages(t *testing.T) {
	photo := mediaFixture(t)
	enc := base64.StdEncoding.EncodeToString(photo)
	call := recipe.Call{
		Column: &recipe.Column{Config: M{"multi_modal_context": []any{M{"column_name": "ref"}}}},
		Row:    M{},
	}
	for _, input := range []any{photo, M{"bytes": photo, "path": "ignored"}, M{"bytes": enc}, M{"type": "image", "mime": "image/png", "data": enc}, "data:image/png;base64," + enc} {
		call.Row["ref"] = input
		refs, err := recipeImages(call)
		if err != nil || len(refs) != 1 || !strings.HasPrefix(refs[0].(string), "data:image/png;base64,") {
			t.Fatal(err)
		}
	}
	for _, input := range []any{M{"path": "/tmp/image.png"}, M{"bytes": "aW52YWxpZA=="}, "https://invalid.example/a.jpg", "data:text/html;base64," + enc} {
		call.Row["ref"] = input
		if _, err := recipeImages(call); err == nil {
			t.Fatal("non-image accepted")
		}
	}
}

func TestRecipeSavedConnection(t *testing.T) {
	s := testService(t)
	const key = "secret-for-recipe-test"
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("X-Fixture") != "saved-only" {
			t.Error("saved credential or custom header missing")
		}
		switch r.URL.Path {
		case "/v1/models":
			http.NotFound(w, r)
		case "/v1/chat/completions":
			respond(w, 200, M{"choices": []M{{"message": M{"content": "ok"}}}})
		default:
			t.Error("unapproved path", r.URL.Path)
		}
	}))
	defer srv.Close()
	base := srv.URL + "/v1"
	saved, err := s.providers(httptest.NewRequest("POST", "/", nil), "", M{
		"provider_type": "custom", "display_name": "fixture", "base_url": base, "models": []any{"test"}, "extra_headers": M{"X-Fixture": "saved-only"},
	})
	if err != nil {
		t.Fatal(err)
	}
	id := str(obj(saved), "id")
	if _, err = s.secret(s.db, providerKey, id, key); err != nil {
		t.Fatal(err)
	}
	options := recipeRequest(t, s, "GET", "providers", nil, 200)
	if len(list(options["providers"])) != 1 || strings.Contains(encode(options), "saved-only") ||
		strings.Contains(encode(options), key) {
		t.Fatal(options)
	}
	cfg := recipeProvider(base, M{"name": "text", "column_type": "llm-text", "prompt": "hello"})
	p := cfg["model_providers"].([]M)[0]
	p["bq_provider_id"] = id
	validation := recipeRequest(t, s, "POST", "validate", M{"recipe": cfg}, 200)
	if validation["valid"] != true || requests.Load() != 0 {
		t.Fatal(validation)
	}
	j := recipeStart(t, s, cfg, M{"rows": 1})
	snap := recipeWait(t, s, j, "completed")
	if requests.Load() != 2 || strings.Contains(encode(snap), key) {
		t.Fatal(snap)
	}
	p["endpoint"] = srv.URL + "/different"
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	p["endpoint"] = base
	p["api_key_env"] = "DIFFERENT_KEY"
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	delete(p, "api_key_env")
	cfg["model_configs"].([]M)[0]["model"] = "inactive"
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	cfg["model_configs"].([]M)[0]["model"] = "test"
	if _, err = s.db.Exec("UPDATE llm_providers SET is_enabled=0 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	recipeRequest(t, s, "POST", "jobs", M{"recipe": cfg}, 400)
	if len(list(recipeRequest(t, s, "GET", "providers", nil, 200)["providers"])) != 0 || requests.Load() != 2 {
		t.Fatal("unexpected use after disabling connection")
	}
}
