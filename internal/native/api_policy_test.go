package native

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestLocalAPIOrigin(t *testing.T) {
	s := testService(t)
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	const origin = "https://client.example"
	const endpoint = "settings/client-access"
	agentAPI(t, s, "PUT", endpoint, M{"origins": []string{"*"}}, 400)
	agentAPI(t, s, "PUT", endpoint, M{"origins": []string{}, "keyless": true}, 400)
	agentAPI(t, s, "PUT", endpoint, M{"origins": []string{origin}, "keyless": true, "confirm_keyless": true}, 200)
	for _, tt := range []struct {
		path, origin, key, method string
		status                    int
	}{
		{"/v1/models", origin, key, "GET", 200},
		{"/v1/models", "https://other.example", key, "GET", 401},
		{"/v1/models", origin, "", "OPTIONS", 204},
		{"/v1/models", origin, "", "GET", 401},
		{"/v1/models", "", "", "GET", 200},
		{"/mcp", "", "", "POST", 401},
		{"/v1/models", "", "bad", "GET", 401},
	} {
		req, _ := http.NewRequestWithContext(t.Context(), tt.method, "http://"+s.public.Addr+tt.path, nil)
		if tt.origin != "" {
			req.Header.Set("Origin", tt.origin)
		}
		if tt.key != "" {
			req.Header.Set("Authorization", "Bearer "+tt.key)
		}
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		resp.Body.Close()
		if resp.StatusCode != tt.status ||
			tt.origin == origin && resp.Header.Get("Access-Control-Allow-Origin") != origin {
			t.Fatal(tt, resp.StatusCode)
		}
	}
}

func TestMLXAutoSwitch(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("opt-in Apple Silicon test")
	}
	root := t.TempDir()
	py := hostenv.Interpreter(root, hostenv.Config{})
	path := join(root, "model")
	if out, e := exec.CommandContext(t.Context(), py, "-IB", join("..", "..", "scripts", "tiny_model.py"), path).CombinedOutput(); e != nil {
		t.Fatal(e, string(out))
	}
	s, e := New(t.Context(), root, hostenv.Config{Python: py}, func(line string) { t.Log(line) })
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	agentAPI(t, s, "POST", "inference/load", M{"model_path": path, "engine": "mlx-lm", "max_seq_length": 512}, 200)
	s.mu.Lock()
	srv := s.models[0]
	id, pid := srv.publicID(), srv.pid
	s.mu.Unlock()
	agentAPI(t, s, "PUT", "settings/client-access", M{"auto_switch": true, "origins": []any{}}, 200)
	agentAPI(t, s, "POST", "settings/client-access", M{"id": id, "pid": pid}, 200)
	agentAPI(t, s, "POST", "settings/native-runtime", M{"action": "alias", "id": id, "alias": "tiny"}, 200)
	agentAPI(t, s, "POST", "inference/unload", M{"model_path": path}, 200)
	key, e := s.startAPI(0)
	if e != nil {
		t.Fatal(e)
	}
	denied := agentAPI(
		t,
		s,
		"POST",
		"auth/api-keys",
		M{"name": "limited", "access": "inference", "models": []string{"other"}},
		200,
	)
	call := func(key string, want int) {
		t.Helper()
		body := `{"model":"tiny","max_tokens":2,"messages":[{"role":"user","content":"blue"}]}`
		req, _ := http.NewRequestWithContext(
			t.Context(),
			"POST",
			"http://"+s.public.Addr+"/v1/chat/completions",
			strings.NewReader(body),
		)
		req.Header.Set("Authorization", "Bearer "+key)
		res, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		var result M
		if res.StatusCode != want || json.Unmarshal(raw, &result) != nil || strings.Contains(string(raw), root) ||
			want == 200 && len(list(result["choices"])) == 0 {
			t.Fatal(res.StatusCode, string(raw))
		}
	}
	call(str(denied, "key"), 404)
	if n, _ := s.ModelState(); n != 0 {
		t.Fatal("unauthorized model activated")
	}
	call(key, 200)
	agentAPI(t, s, "POST", "inference/unload", M{"model_path": path}, 200)
	if e = os.WriteFile(join(path, "config.json"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	call(key, 409)
}
