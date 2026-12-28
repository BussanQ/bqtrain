package native

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type editorSessions struct {
	sync.Mutex
	running map[string]*editorPreviewSession
}
type editorThreadKey struct{}

type sceneOperation struct {
	sent       time.Time
	id, method string
	payload    M
	ctx        context.Context
	done       chan M
}
type editorPreviewSession struct {
	sync.Mutex
	ctx                                        context.Context
	stop                                       context.CancelFunc
	id, server, revision, thread, project, key string
	authority, code, token                     string
	started, lastTick, lastUser                time.Time
	paired                                     bool
	frame, scene                               string
	serial                                     int
	queue                                      []*sceneOperation
	waiting                                    *sceneOperation
}

func sceneTools(id string) []any {
	def := func(name, desc string, schema M) M {
		return M{
			"name":             name,
			"description":      desc,
			"inputSchema":      schema,
			"annotations":      M{"readOnlyHint": name == "get_scene"},
			"confirm_required": true,
		}
	}
	vector := func(min, max float64) M {
		return M{
			"type":     "array",
			"minItems": float64(3),
			"maxItems": float64(3),
			"items":    M{"type": "number", "minimum": min, "maximum": max},
		}
	}
	kinds := []any{"cube", "sphere", "cylinder"}
	switch id {
	case "blender":
		kinds = append(kinds, "cone", "torus", "ico_sphere")
	case "godot":
		kinds = append(kinds, "cone", "torus")
	case "unity":
		kinds = append(kinds, "capsule")
	case "unreal":
		kinds = append(kinds, "cone", "plane")
	}
	out := []any{
		def("get_scene", "读取当前已配对场景中的对象、位置和尺寸摘要。", M{"type": "object", "properties": M{}, "additionalProperties": false}),
	}
	for _, edit := range []bool{false, true} {
		props := M{
			"name": M{
				"type":      "string",
				"minLength": float64(1),
				"maxLength": float64(60),
				"pattern":   "^[^/\\\\:\\x00-\\x1f]+$",
			},
			"position":         vector(-100000, 100000),
			"scale":            vector(0.001, 10000),
			"rotation_degrees": vector(-3600, 3600),
		}
		if id != "unreal" {
			props["color"] = M{"type": "string", "pattern": "^#[a-fA-F0-9]{6}$"}
		}
		required := []any{"name"}
		key, desc := "update_meshes", "按名称修改场景内的对象。只修改明确给出的属性，旋转以度为单位。"
		if !edit {
			props["kind"] = M{"type": "string", "enum": kinds}
			required = append(required, "kind", "position")
			key, desc = "add_meshes", "在当前场景中添加基本几何体，名称不得重复，旋转使用角度。不会保存项目。"
		}
		if id == "unreal" {
			key = strings.Replace(key, "meshes", "actors", 1)
		}
		schema := toolParameters(
			M{
				"objects": M{
					"type":     "array",
					"minItems": float64(1),
					"maxItems": float64(64),
					"items":    toolParameters(props, required...),
				},
			},
			"objects",
		)
		out = append(out, def(key, desc, schema))
	}
	return out
}
func (s *Service) editorSession(server string) *editorPreviewSession {
	s.editors.Lock()
	defer s.editors.Unlock()
	return s.editors.running[server]
}
func (s *Service) editorConnected(server string) bool {
	v := s.editorSession(server)
	if v == nil {
		return false
	}
	v.Lock()
	defer v.Unlock()
	return v.ctx.Err() == nil && v.paired && time.Since(v.lastTick) < 12*time.Second
}

func (s *Service) sceneCall(ctx context.Context, cfg M, name string, a M) (M, error) {
	id := str(cfg, "id")
	v := s.editorSession(id)
	if v == nil {
		return nil, errors.New("请先在本地工具中打开编辑器预览并配对")
	}
	thread, _ := ctx.Value(editorThreadKey{}).(string)
	if v.thread != "" && thread != v.thread || cfg["updated_at"] != v.revision ||
		encode(cfg["tools"]) != encode(sceneTools(v.key)) {
		return nil, noAccess
	}
	if _, e := projectToolScope(s.db, M{"thread_id": thread, "project_id": v.project, "mcp_enabled": true, "mcp_server_ids": []any{id}}); e != nil {
		return nil, e
	}
	seen := map[string]bool{}
	for _, item := range list(a["objects"]) {
		objName := str(obj(item), "name")
		if strings.TrimSpace(objName) == "" || seen[objName] || len(obj(item)) < 2 {
			return nil, errors.New("请检查对象名称和待修改的属性")
		}
		seen[objName] = true
	}
	data, e := v.enqueue(ctx, name, a, true)
	if e != nil {
		return nil, e
	}
	return M{"structuredContent": data}, nil
}
func (v *editorPreviewSession) enqueue(ctx context.Context, method string, a M, wait bool) (M, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	task := &sceneOperation{id: randomID(), method: method, payload: a, ctx: ctx, done: make(chan M, 1)}
	v.Lock()
	if v.ctx.Err() != nil || !v.paired || time.Since(v.lastTick) > 12*time.Second || len(v.queue) >= 10 {
		v.Unlock()
		return nil, errors.New("编辑器尚未配对、已经离线或操作队列已满")
	}
	if !wait {
		task.ctx = v.ctx
	}
	v.queue = append(v.queue, task)
	v.Unlock()
	if !wait {
		return M{"queued": true}, nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-v.ctx.Done():
		return nil, noAccess
	case answer := <-task.done:
		if answer["error"] != nil && answer["error"] != "" {
			return nil, errors.New("编辑器未完成操作，请检查所选场景和对象名称")
		}
		return answer, nil
	}
}

func previewImage(frame string) (string, error) {
	if len(frame) > 3<<20 {
		return "", errors.New("预览帧过大")
	}
	data, e := base64.StdEncoding.DecodeString(frame)
	if e != nil {
		return "", invalidMCP
	}
	cfg, typ, e := image.DecodeConfig(bytes.NewReader(data))
	if e != nil || typ != "jpeg" && typ != "png" || cfg.Width < 2 || cfg.Height < 2 || cfg.Width > 4096 ||
		cfg.Height > 4096 ||
		cfg.Width*cfg.Height > 5000000 {
		return "", invalidMCP
	}
	return "data:image/" + typ + ";base64," + frame, nil
}

// Only the editor plugin listens for work. It dials a temporary IPv4
// loopback endpoint with no cookies, no CORS and an expiring pairing code.
func (v *editorPreviewSession) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.Method != "POST" || r.Host != v.authority || r.Header.Get("Origin") != "" || r.URL.RawQuery != "" ||
		v.ctx.Err() != nil {
		http.NotFound(w, r)
		return
	}
	pair := r.URL.Path == "/pair"
	if !pair && r.URL.Path != "/tick" {
		http.NotFound(w, r)
		return
	}
	v.Lock()
	if pair {
		if v.paired || time.Since(v.started) > 5*time.Minute ||
			subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+v.code)) != 1 {
			v.Unlock()
			http.NotFound(w, r)
			return
		}
	} else if !v.paired || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+v.token)) != 1 {
		v.Unlock()
		http.NotFound(w, r)
		return
	}
	v.Unlock()
	raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	var input M
	if e != nil || json.Unmarshal(raw, &input) != nil || input == nil {
		w.WriteHeader(400)
		return
	}
	if pair {
		v.Lock()
		if v.paired || v.ctx.Err() != nil || input["editor"] != v.key {
			v.Unlock()
			w.WriteHeader(409)
			return
		}
		v.paired = true
		v.code = ""
		v.lastTick = time.Now()
		token := v.token
		v.Unlock()
		respond(w, 200, M{"token": token, "editor": v.key, "max_side": 1280})
		return
	}
	var frame string
	if encoded := str(input, "frame"); encoded != "" {
		frame, e = previewImage(encoded)
		if e != nil {
			w.WriteHeader(400)
			return
		}
	}
	reply := obj(input["reply"])
	if len(encode(reply)) > 256<<10 || strings.Contains(encode(reply), v.token) {
		w.WriteHeader(400)
		return
	}
	v.Lock()
	defer v.Unlock()
	if v.ctx.Err() != nil {
		w.WriteHeader(410)
		return
	}
	v.lastTick = time.Now()
	if frame != "" {
		v.frame = frame
		v.serial++
	}
	if title := str(input, "scene"); title != "" && len(title) < 512 {
		v.scene = title
	}
	if v.waiting != nil {
		if reply["id"] == v.waiting.id {
			delete(reply, "id")
			v.waiting.done <- reply
			v.waiting = nil
		} else if v.waiting.ctx.Err() != nil || time.Since(v.waiting.sent) > 20*time.Second {
			v.waiting.done <- M{"error": "timeout"}
			v.waiting = nil
		}
	}
	output := M{"ok": true}
	for v.waiting == nil && len(v.queue) > 0 {
		item := v.queue[0]
		v.queue = v.queue[1:]
		if item.ctx.Err() != nil || v.ctx.Err() != nil {
			continue
		}
		// Never replay a mutation after a lost HTTP response.
		output["command"] = M{"id": item.id, "method": item.method, "arguments": item.payload}
		item.sent = time.Now()
		v.waiting = item
	}
	respond(w, 200, output)
}

func (v *editorPreviewSession) status(last int) M {
	v.Lock()
	defer v.Unlock()
	v.lastUser = time.Now()
	out := M{
		"id":         v.id,
		"connected":  v.paired && time.Since(v.lastTick) < 12*time.Second,
		"serial":     v.serial,
		"scene":      v.scene,
		"thread_id":  v.thread,
		"project_id": v.project,
	}
	if v.code != "" {
		_, port, _ := net.SplitHostPort(v.authority)
		out["pairing_code"] = port + "-" + v.code
		out["expires_at"] = v.started.Add(5 * time.Minute).UnixMilli()
	}
	if v.serial > last {
		out["frame"] = v.frame
	}
	return out
}

func (s *Service) openEditorPreview(cfg M, m M) (M, error) {
	id := str(cfg, "id")
	thread := str(m, "thread_id")
	project, e := projectToolScope(
		s.db,
		M{"mcp_enabled": true, "mcp_server_ids": []any{id}, "thread_id": thread, "project_id": m["project_id"]},
	)
	if e != nil || thread != "" && !scopeExists(s.db, "threads/"+thread) {
		return nil, noAccess
	}
	resources := []string{id}
	if thread != "" {
		resources = append(resources, "threads/"+thread)
	}
	if project != "" {
		resources = append(resources, "projects/"+project)
	}
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return nil, e
	}
	life, release := s.agentContext(s.ctx, resources...)
	ctx, stop := context.WithTimeout(life, 2*time.Hour)
	v := &editorPreviewSession{
		ctx:       ctx,
		stop:      stop,
		server:    id,
		revision:  str(cfg, "updated_at"),
		thread:    thread,
		project:   project,
		key:       str(cfg, "builtin_id"),
		id:        randomID(),
		authority: listener.Addr().String(),
		code:      randomID(),
		token:     randomID(),
		started:   time.Now(),
		lastUser:  time.Now(),
	}
	hub := &s.editors
	hub.Lock()
	if hub.running == nil {
		hub.running = map[string]*editorPreviewSession{}
	}
	if old := hub.running[id]; old != nil {
		old.stop()
	}
	hub.running[id] = v
	hub.Unlock()
	srv := http.Server{
		Handler:           v,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		IdleTimeout:       20 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	s.wg.Go(func() { defer stop(); _ = srv.Serve(listener) })
	s.wg.Go(func() {
		defer release()
		tick := time.NewTicker(2 * time.Second)
		defer tick.Stop()
		defer func() {
			srv.Close()
			hub.Lock()
			if hub.running[id] == v {
				delete(hub.running, id)
			}
			hub.Unlock()
		}()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				v.Lock()
				stale := !v.paired && time.Since(v.started) > 5*time.Minute ||
					v.paired && time.Since(v.lastTick) > time.Minute ||
					time.Since(v.lastUser) > 90*time.Second
				v.Unlock()
				if stale {
					stop()
					return
				}
			}
		}
	})
	current, e := connector(s.db, id)
	if e != nil || current["updated_at"] != cfg["updated_at"] {
		stop()
		return nil, noAccess
	}
	return v.status(0), nil
}

func (s *Service) editorPreview(r *http.Request, info editorInfo, op string, m M) (any, error) {
	cfg, e := builtinByName(s.db, info.key)
	if e != nil || cfg["is_enabled"] != true || !s.cfg.Tools || info.key == "figma" {
		return nil, noAccess
	}
	id := str(cfg, "id")
	if op == "preview" && r.Method == "POST" {
		if m["confirmed"] != true || m["if_updated_at"] != cfg["updated_at"] {
			return nil, noAccess
		}
		return s.openEditorPreview(cfg, m)
	}
	_, session, _ := strings.Cut(op, "/")
	v := s.editorSession(id)
	if v == nil || v.id != session || v.revision != cfg["updated_at"] || v.ctx.Err() != nil {
		return nil, errors.New("预览已结束，请重新配对")
	}
	switch r.Method {
	case "DELETE":
		v.stop()
		return M{"ok": true}, nil
	case "GET":
		n, _ := strconv.Atoi(r.URL.Query().Get("after"))
		return v.status(n), nil
	case "POST":
		kind := str(m, "gesture")
		if !slices.Contains([]string{"orbit", "pan", "zoom", "focus"}, kind) {
			return nil, noAccess
		}
		for _, axis := range []string{"dx", "dy"} {
			if n, ok := m[axis].(float64); !ok || n < -2 || n > 2 {
				return nil, noAccess
			}
		}
		return v.enqueue(r.Context(), "gesture", M{"kind": kind, "dx": m["dx"], "dy": m["dy"]}, false)
	}
	return nil, noAccess
}
