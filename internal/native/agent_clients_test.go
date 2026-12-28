package native

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"bqtrain/internal/agentcli"
)

func TestClientModelLocal(t *testing.T) {
	if os.Getenv("BQTRAIN_MLX_TEST") != "1" || runtime.GOOS != "darwin" || runtime.GOARCH != "arm64" {
		t.Skip("requires isolated MLX")
	}
	root := t.TempDir()
	model := join(root, "model")
	py := os.Getenv("BQTRAIN_PYTHON")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if b, e := exec.CommandContext(ctx, py, "-IB", "../../scripts/tiny_model.py", model).CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	target, stop, e := StartClientModel(
		ctx,
		root,
		agentcli.Options{Agent: "pi", Model: model, Context: 512, Engine: "mlx-lm", Serve: true},
		func(string) {},
	)
	if e != nil {
		t.Fatal(e)
	}
	stopped := false
	defer func() {
		if !stopped {
			stop()
		}
	}()
	for _, path := range []string{"/responses", "/messages"} {
		input := M{"model": target.Model, "input": "test", "max_output_tokens": 2}
		if path == "/messages" {
			input = M{"model": target.Model, "messages": []M{{"role": "user", "content": "test"}}, "max_tokens": 2}
		}
		req, _ := http.NewRequestWithContext(ctx, "POST", target.Base+path, strings.NewReader(encode(input)))
		req.Header.Set("Authorization", "Bearer "+target.Key)
		res, e := loopback.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		var result M
		err := json.NewDecoder(res.Body).Decode(&result)
		res.Body.Close()
		if err != nil || res.StatusCode != 200 || result["model"] != target.Model || result["usage"] == nil {
			t.Fatal(err, res.StatusCode, result)
		}
	}
	stop()
	stopped = true
	if _, e := os.Stat(join(root, "workspace", "bqtrain.db")); !os.IsNotExist(e) {
		t.Fatal("created owner database")
	}
	if res, e := loopback.Get(target.Base + "/models"); e == nil {
		res.Body.Close()
		t.Fatal("temporary API still open")
	}
}
func TestClientSettings(t *testing.T) {
	s := testService(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	const path = "settings/agent-clients"
	listResult := agentAPI(t, s, "GET", path, nil, 200)
	if len(list(listResult["clients"])) != 10 {
		t.Fatal("missing client profiles")
	}
	preview := agentAPI(t, s, "POST", path, M{"model": "example with spaces", "agent": "claude", "preview": true}, 200)
	if !strings.Contains(str(preview, "command"), "--no-launch") {
		t.Fatal(preview)
	}
	agentAPI(t, s, "POST", path, M{"model": "test", "agent": "unknown"}, 400)
	agentAPI(t, s, "POST", path, M{"model": "test", "agent": "codex", "api_key": "fixture"}, 400)
	agentAPI(t, s, "POST", path, M{"model": "test", "agent": "codex", "server": "https://example.invalid?secret=1"}, 400)
}
