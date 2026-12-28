package native

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func protocolFixture(t *testing.T) (*Service, M) {
	t.Helper()
	engine := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v M
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			t.Error(e)
			return
		}
		switch r.URL.Path {
		case "/apply-template":
			respond(w, 200, M{"prompt": "fixture"})
			return
		case "/tokenize":
			respond(w, 200, M{"tokens": []int{0, 1, 2, 3, 4, 5, 6}})
			return
		case "/v1/chat/completions":
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if v["model"] != "local" || v["native_tools"] != nil || v["enable_tools"] != nil || v["mcp_enabled"] != nil {
			t.Error("workspace privileges crossed inference boundary")
		}
		messages := list(v["messages"])
		follow := obj(messages[len(messages)-1])["role"] == "tool"
		if follow {
			last := obj(messages[len(messages)-1])
			if last["tool_call_id"] != "fixture-1" || last["content"] != "test value" {
				t.Error(last)
			}
		}
		text := "你好"
		if follow {
			text = "followup"
		}
		usage := M{"prompt_tokens": 7, "completion_tokens": 2, "total_tokens": 9}
		role := M{"role": "assistant"}
		hasTool := len(list(v["tools"])) > 0 && !follow
		finish := "stop"
		if hasTool {
			finish = "tool_calls"
		}
		name := "lookup"
		arg := "{\"value\":\"abc\"}"
		if strings.Contains(encode(v["tools"]), "raw_tool") {
			name = "raw_tool"
			arg = "{\"input\":\"raw text\"}"
		}
		call := func(a string) []M {
			return []M{{"index": 0, "id": "fixture-1", "type": "function", "function": M{"name": name, "arguments": a}}}
		}
		if v["stream"] == true {
			w.Header().Set("Content-Type", "text/event-stream")
			emit := func(delta M, reason any) {
				fmt.Fprint(
					w,
					"data: "+encode(M{"choices": []M{{"index": 0, "delta": delta, "finish_reason": reason}}})+"\n\n",
				)
			}
			emit(role, nil)
			if hasTool {
				emit(M{"tool_calls": call(arg[:6])}, nil)
				emit(M{"tool_calls": []M{{"index": 0, "function": M{"arguments": arg[6:]}}}}, nil)
			} else {
				for _, r := range text {
					emit(M{"content": string(r)}, nil)
				}
			}
			emit(M{}, finish)
			fmt.Fprint(w, "data: "+encode(M{"usage": usage, "choices": []any{}})+"\n\ndata: [DONE]\n\n")
			return
		}
		if hasTool {
			role["tool_calls"] = call(arg)
		} else {
			role["content"] = text
		}
		respond(w, 200, M{"choices": []M{{"message": role, "finish_reason": finish}}, "usage": usage})
	}))
	t.Cleanup(engine.Close)
	s := testService(t)
	model := &server{
		alias: "local",
		id:    "tiny",
		file:  "/private/hidden/fixture.gguf",
		base:  engine.URL,
		ctx:   4096,
		tools: true,
	}
	s.mu.Lock()
	s.models = []*server{model}
	s.mu.Unlock()
	t.Cleanup(func() { s.mu.Lock(); s.models = nil; s.mu.Unlock() })
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	return s, M{"model": model.publicID(), "base": "http://" + s.public.Addr, "key": key}
}
func TestClientProtocolSDK(t *testing.T) {
	py := os.Getenv("BQTRAIN_PROTOCOL_CLIENTS")
	if py == "" {
		t.Skip("set BQTRAIN_PROTOCOL_CLIENTS to an isolated Python with openai and anthropic")
	}
	_, cfg := protocolFixture(t)
	cmd := exec.CommandContext(t.Context(), py, "-IB", "../../scripts/client_protocol.py")
	cmd.Stdin = strings.NewReader(encode(cfg))
	cmd.Env = []string{"HOME=" + t.TempDir(), "PATH=" + os.Getenv("PATH"), "SYSTEMROOT=" + os.Getenv("SYSTEMROOT")}
	out, e := cmd.CombinedOutput()
	if e != nil {
		t.Fatal(e, string(out))
	}
	t.Log(string(out))
}
func TestClientProtocolGrants(t *testing.T) {
	s, cfg := protocolFixture(t)
	key := str(cfg, "key")
	msg := M{"model": cfg["model"], "messages": []M{{"role": "user", "content": "hi"}}, "max_tokens": 32}
	call := func(path string, body M, auth, x string, status int) string {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), "POST", str(cfg, "base")+path, strings.NewReader(encode(body)))
		if x != "" {
			req.Header.Set("x-api-key", x)
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		res, e := loopback.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != status || strings.Contains(string(data), "/private/") {
			t.Fatal(res.StatusCode, string(data))
		}
		return string(data)
	}
	call(messagePath, msg, key, key, 401)
	call(messagePath, msg, "", "invalid", 401)
	call(messagePath, msg, "", key, 200)
	call(responsePath, M{"model": cfg["model"], "input": "ok"}, key, "", 200)
	call(responsePath, M{"model": cfg["model"], "input": "ok", "native_tools": true}, key, "", 400)
	call(responsePath, M{"model": cfg["model"], "input": "ok", "previous_response_id": "other"}, key, "", 400)
	call(
		responsePath,
		M{
			"model": cfg["model"],
			"input": []M{
				{
					"role":    "user",
					"content": []M{{"type": "input_image", "image_url": "https://example.invalid/secret.jpg"}},
				},
			},
		},
		key,
		"",
		400,
	)
	denied := agentAPI(
		t,
		s,
		"POST",
		"auth/api-keys",
		M{"name": "limited", "access": "inference", "models": []string{"other"}},
		200,
	)
	call(messagePath, msg, "", str(denied, "key"), 404)
	call(countPath, msg, "", str(denied, "key"), 404)
	result := call(
		responsePath,
		M{"model": cfg["model"], "input": "text", "stream": true, "tools": []M{{"type": "custom", "name": "raw_tool"}}},
		key,
		"",
		200,
	)
	for _, marker := range []string{"response.created", "response.output_item.added", "response.custom_tool_call_input.delta", "raw text", "response.completed"} {
		if !strings.Contains(result, marker) {
			t.Fatal(marker, result)
		}
	}
	for _, route := range []string{messagePath, responsePath} {
		broken := &clientProtocol{path: route}
		w := httptest.NewRecorder()
		if _, ok := broken.write(w, strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\n"), "fixture", true); ok ||
			strings.Contains(w.Body.String(), "response.completed") {
			t.Fatal("accepted a broken stream")
		}
	}
}
