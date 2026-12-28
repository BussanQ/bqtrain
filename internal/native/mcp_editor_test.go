package native

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const editorRouteBase = connectorsRoute + "builtins/"

func TestConnectorEditorCatalog(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	var tools []M
	r := mediaCall(t, s, "GET", "/api/"+editorRouteBase[:len(editorRouteBase)-1]+"?detect=false", nil, 200)
	if json.Unmarshal(r.Body.Bytes(), &tools) != nil || len(tools) != 6 {
		t.Fatal(r.Body)
	}
	for _, row := range tools {
		key := str(row, "builtin_id")
		if key == "figma" {
			continue
		}
		rsp := mediaCall(t, s, "GET", "/api/"+editorRouteBase+key+"/adapter.zip", nil, 200)
		z, e := zip.NewReader(bytes.NewReader(rsp.Body.Bytes()), int64(rsp.Body.Len()))
		if e != nil || len(z.File) != len(editorPackages[key]) {
			t.Fatal(key, e)
		}
		for _, item := range z.File {
			if item.UncompressedSize64 < 50 || !filepath.IsLocal(item.Name) {
				t.Fatal("invalid package")
			}
		}
		path := editorRouteBase + key
		agentAPI(t, s, "PUT", path, M{"is_enabled": true, "editor_mode": "bridge"}, 400)
		entry := agentAPI(t, s, "PUT", path, M{"is_enabled": true, "consent": true, "editor_mode": "bridge"}, 200)
		id := str(entry, "id")
		if entry["builtin_id"] != key || !strings.HasPrefix(id, "bqm-") {
			t.Fatal(entry)
		}
		agentAPI(t, s, "PUT", connectorsRoute+id, M{"url": "https://example.invalid"}, 400)
		agentAPI(t, s, "PUT", connectorsRoute+id, M{"tool_permissions": M{"get_scene": "allow"}}, 400)
		agentAPI(t, s, "POST", path+"/preview", M{"if_updated_at": entry["updated_at"]}, 400)
		agentAPI(t, s, "PUT", path, M{"is_enabled": false, "if_updated_at": entry["updated_at"]}, 200)
		agentAPI(t, s, "PUT", path, M{"is_enabled": false, "if_updated_at": entry["updated_at"]}, 400)
	}
}
func TestConnectorEditorInstall(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	for _, k := range []string{"unity", "unreal", "godot"} {
		dir := t.TempDir()
		switch k {
		case "unity":
			for _, name := range []string{"Assets", "ProjectSettings"} {
				if e := os.Mkdir(join(dir, name), 0700); e != nil {
					t.Fatal(e)
				}
			}
		case "godot":
			if e := os.WriteFile(join(dir, "project.godot"), nil, 0600); e != nil {
				t.Fatal(e)
			}
		case "unreal":
			if e := os.WriteFile(join(dir, "demo.uproject"), []byte("{}"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		path := editorRouteBase + k + "/install"
		agentAPI(t, s, "POST", path, M{"project_path": dir}, 400)
		call := func(status int) { agentAPI(t, s, "POST", path, M{"project_path": dir, "consent": true}, status) }
		call(200)
		call(200)
		first := join(dir, editorPackages[k][0].name)
		if b, e := os.ReadFile(first); e != nil || len(b) < 50 {
			t.Fatal(k, e)
		}
		if e := os.WriteFile(first, []byte("keep"), 0600); e != nil {
			t.Fatal(e)
		}
		call(400)
		if b, _ := os.ReadFile(first); string(b) != "keep" {
			t.Fatal("existing adapter overwritten")
		}
		if k == "godot" {
			if e := os.Remove(first); e != nil {
				t.Fatal(e)
			}
			if e := os.WriteFile(join(dir, editorPackages[k][1].name), []byte("keep"), 0600); e != nil {
				t.Fatal(e)
			}
			call(400)
			if _, e := os.Stat(first); !os.IsNotExist(e) {
				t.Fatal("partial installation")
			}
		}
	}
}
func TestConnectorEditorUnreal(t *testing.T) {
	s := testService(t)
	s.cfg.Tools = true
	dir := t.TempDir()
	if e := os.WriteFile(join(dir, "demo.uproject"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	path := editorRouteBase + "unreal"
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-MCP-Capability-Token") != "synthetic-access" || r.URL.Path != "/mcp" {
			t.Error("unexpected MCP request")
		}
		var req M
		_ = json.NewDecoder(r.Body).Decode(&req)
		respond(w, 200, mcpResult(req))
	}))
	defer service.Close()
	_, port, _ := net.SplitHostPort(service.Listener.Addr().String())
	n, _ := strconv.Atoi(port)
	body := M{"consent": true, "is_enabled": true, "editor_mode": "mcp", "port": n, "project_path": dir}
	if r := agentAPI(t, s, "POST", path+"/test", body, 200); r["ok"] != false {
		t.Fatal("token not required")
	}
	if e := os.MkdirAll(join(dir, "Saved", "MCP"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(join(dir, "Saved", "MCP", "capability-token"), []byte("synthetic-access\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if r := agentAPI(t, s, "POST", path+"/test", body, 200); r["ok"] != true {
		t.Fatal(r)
	}
	cfg := agentAPI(t, s, "PUT", path, body, 200)
	if strings.Contains(encode(cfg), "synthetic-access") {
		t.Fatal("token leaked")
	}
	id := str(cfg, "id")
	agentAPI(t, s, "POST", connectorsRoute+id+"/refresh", M{}, 200)
	available, e := desktopTools(s.db, M{"mcp_enabled": true, "mcp_server_ids": []any{id}}, false)
	if e != nil || len(available) == 0 {
		t.Fatal(e)
	}
	for _, tool := range available {
		if tool.allow {
			t.Fatal("unexpected grant")
		}
		if _, _, e = s.invoke(t.Context(), tool, M{"query": "steam"}, nil, 1024); e != nil {
			t.Fatal(e)
		}
	}
}

func testSceneSession(t *testing.T, s *Service) (M, M, string) {
	t.Helper()
	s.cfg.Tools = true
	path := editorRouteBase + "blender"
	cfg := agentAPI(t, s, "PUT", path, M{"consent": true, "editor_mode": "bridge", "is_enabled": true}, 200)
	active := agentAPI(t, s, "POST", path+"/preview", M{"confirmed": true, "if_updated_at": cfg["updated_at"]}, 200)
	return cfg, active, path + "/preview/" + str(active, "id")
}
func TestConnectorEditorPairing(t *testing.T) {
	s := testService(t)
	cfg, preview, path := testSceneSession(t, s)
	port, code, _ := strings.Cut(str(preview, "pairing_code"), "-")
	endpoint := "http://127.0.0.1:" + port
	request := func(method, token, origin string, payload M, status int) M {
		req, e := http.NewRequestWithContext(t.Context(), "POST", endpoint+method, strings.NewReader(encode(payload)))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		res, e := loopback.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if res.StatusCode != status {
			t.Fatal(res.StatusCode)
		}
		var result M
		if status == 200 && json.NewDecoder(res.Body).Decode(&result) != nil {
			t.Fatal("Invalid response")
		}
		return result
	}
	body := M{"editor": "blender"}
	request("/pair", code, "https://example.invalid", body, 404)
	request("/pair", "wrong", "", body, 404)
	request("/pair", code, "", M{"editor": "unity"}, 409)
	token := str(request("/pair", code, "", body, 200), "token")
	request("/pair", code, "", body, 404)
	request("/tick", code, "", M{}, 404)
	request("/tick", token, "", M{"frame": "invalid"}, 400)
	var pixels bytes.Buffer
	_ = png.Encode(&pixels, image.NewRGBA(image.Rect(0, 0, 16, 16)))
	request("/tick", token, "", M{"frame": base64.StdEncoding.EncodeToString(pixels.Bytes()), "scene": "test"}, 200)
	state := agentAPI(t, s, "GET", path, nil, 200)
	if state["connected"] != true || state["pairing_code"] != nil ||
		!strings.HasPrefix(str(state, "frame"), "data:image/png;") ||
		strings.Contains(encode(state), token) {
		t.Fatal(state)
	}
	if report := agentAPI(t, s, "GET", path+"?after=1", nil, 200); report["frame"] != nil {
		t.Fatal("duplicate frame")
	}
	agentAPI(t, s, "POST", path, M{"gesture": "execute"}, 400)
	agentAPI(t, s, "POST", path, M{"gesture": "orbit", "dx": 0.2, "dy": 0}, 200)
	op := obj(request("/tick", token, "", M{}, 200)["command"])
	if op["method"] != "gesture" {
		t.Fatal(op)
	}
	if res := request("/tick", token, "", M{}, 200); res["command"] != nil {
		t.Fatal("operation replay")
	}
	request("/tick", token, "", M{"reply": M{"id": op["id"], "result": M{}}}, 200)
	agentAPI(t, s, "PUT", connectorsRoute+str(cfg, "id"), M{"is_enabled": false}, 200)
	if s.editorConnected(str(cfg, "id")) {
		t.Fatal("preview active after disabling")
	}
}

func TestConnectorEditorBlender(t *testing.T) {
	python := os.Getenv("BQTRAIN_BPY_PYTHON")
	if python == "" {
		t.Skip("requires isolated bpy")
	}
	s := testService(t)
	cfg, preview, path := testSceneSession(t, s)
	id := str(cfg, "id")
	ctx, stop := context.WithTimeout(t.Context(), 40*time.Second)
	defer stop()
	script := `
import runpy, sys, time
m=runpy.run_path(sys.argv[1])
m["register"]()
port, code=sys.argv[2].split("-")
grant=m["_rpc"](int(port),code,"pair",{"editor":"blender"})
m["_state"].update(token=grant["token"],port=int(port),preview=False)
while True:
  pause=m["_tick"]()
  if pause is None: break
  time.sleep(pause)
m["unregister"]()
`
	file, _ := filepath.Abs("editor_adapters/blender.py")
	cmd := exec.CommandContext(ctx, python, "-IB", "-c", script, file, str(preview, "pairing_code"))
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+home, "USERPROFILE="+home)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if e := cmd.Start(); e != nil {
		t.Fatal(e)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	for !s.editorConnected(id) {
		select {
		case e := <-done:
			t.Fatal("bpy", e, out.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(40 * time.Millisecond):
		}
	}
	specs, e := desktopTools(s.db, M{"mcp_enabled": true, "mcp_server_ids": []any{id}}, false)
	if e != nil || len(specs) != 3 {
		t.Fatal(e)
	}
	invoke := func(name string, a M) M {
		for _, tool := range specs {
			if tool.remote != name {
				continue
			}
			if tool.allow || !tool.accepts(a) {
				t.Fatalf("unavailable %s", name)
			}
			result, _, e := s.invoke(ctx, tool, a, nil, 64<<10)
			var value M
			if e != nil || json.Unmarshal([]byte(result), &value) != nil {
				t.Fatal(e, result)
			}
			return obj(value["result"])
		}
		t.Fatal("not found")
		return nil
	}
	of := func(row M) M { return M{"objects": []any{row}} }
	xyz := func(a, b, c float64) []any { return []any{a, b, c} }
	invoke("add_meshes", of(M{"name": "fixture", "kind": "sphere", "color": "#224455", "position": xyz(-1, 2, 3)}))
	invoke("update_meshes", of(M{"name": "fixture", "color": "#ff11ee", "position": xyz(4, 5, 6), "scale": xyz(2, 2, 2)}))
	data := invoke("get_scene", M{})
	found := false
	for _, v := range list(data["objects"]) {
		row := obj(v)
		if row["name"] == "fixture" && encode(row["position"]) == "[4,5,6]" && encode(row["scale"]) == "[2,2,2]" {
			found = true
		}
	}
	if !found {
		t.Fatal(data)
	}
	agentAPI(t, s, "DELETE", path, nil, 200)
	if e := <-done; e != nil {
		t.Fatal(e, out.String())
	}
	t.Log("Go → loopback → Blender bpy → scene readback verified")
}

func TestConnectorEditorGodot(t *testing.T) {
	exe := os.Getenv("BQTRAIN_TEST_GODOT")
	if exe == "" {
		t.Skip("requires headless Godot 4")
	}
	dir, home := t.TempDir(), t.TempDir()
	project := "[application]\nconfig/name=\"BQTrain adapter test\"\n[editor_plugins]\nenabled=PackedStringArray(\"res://addons/bqtrain/plugin.cfg\")\n"
	if e := os.WriteFile(join(dir, "project.godot"), []byte(project), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := installAdapter(dir, "godot"); e != nil {
		t.Fatal(e)
	}
	run := func(args ...string) string {
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"--headless", "--path", dir}, args...)...)
		cmd.Dir = dir
		cmd.Env = append(
			os.Environ(),
			"HOME="+home,
			"USERPROFILE="+home,
			"XDG_DATA_HOME="+home,
			"XDG_CONFIG_HOME="+home,
			"XDG_CACHE_HOME="+home,
		)
		data, e := cmd.CombinedOutput()
		if e != nil || bytes.Contains(data, []byte("SCRIPT ERROR")) || bytes.Contains(data, []byte("Parse Error")) {
			t.Fatal(e, string(data))
		}
		return string(data)
	}
	run("--editor", "--quit-after", "12")
	script := `extends SceneTree
const Ops = preload("res://addons/bqtrain/scene.gd")
func _initialize():
    var fixture := Node3D.new()
    fixture.name = "Fixture"
    root.add_child(fixture)
    Ops.operate(fixture,"add_meshes",{"objects":[{"name":"Ring","kind":"torus","color":"#aabbcc","position":[2.0,1,0]}]})
    Ops.operate(fixture,"update_meshes",{"objects":[{"name":"Ring","rotation_degrees":[25,50,0],"position":[6,2,1]}]})
    var result := Ops.operate(fixture,"get_scene",{})
    print("BQFixture:",JSON.stringify(result))
    fixture.free()
    quit()
`
	if e := os.WriteFile(join(dir, "verify.gd"), []byte(script), 0600); e != nil {
		t.Fatal(e)
	}
	result := run("--script", "verify.gd")
	for _, line := range strings.Split(result, "\n") {
		if data, ok := strings.CutPrefix(line, "BQFixture:"); ok {
			var scene M
			if json.Unmarshal([]byte(data), &scene) != nil || len(list(scene["objects"])) != 1 {
				t.Fatal(result)
			}
			row := obj(list(scene["objects"])[0])
			if row["name"] != "Ring" || encode(row["position"]) != "[6,2,1]" {
				t.Fatal(result)
			}
			t.Log(line)
			return
		}
	}
	t.Fatal(result)
}
