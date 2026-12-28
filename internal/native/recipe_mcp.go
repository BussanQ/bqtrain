package native

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type recipeToolset struct {
	functions   []M
	origins     map[string]M
	definitions map[string]M
	timeout     time.Duration
	maxTurns    int
}

func recipeMCPAddress(spec M) (string, error) {
	switch str(spec, "provider_type") {
	case "stdio":
		if str(spec, "api_key_env") != "" {
			return "", errors.New("stdio 请使用不依赖密钥的独立程序")
		}
		args := spec["args"]
		if args == nil {
			args = []any{}
		}
		command, e := commandSpec(M{"command": spec["command"], "arguments": args})
		if e != nil {
			return "", e
		}
		return stdioPrefix + base64.RawURLEncoding.EncodeToString([]byte(encode(command))), nil
	case "streamable_http", "sse":
		endpoint := str(spec, "endpoint")
		if !safeEndpoint(endpoint) {
			return "", invalidServer
		}
		if name := str(spec, "api_key_env"); name != "" && !varName.MatchString(name) {
			return "", errors.New("MCP 环境变量名无效")
		}
		return endpoint, nil
	}
	return "", errors.New("请选择 streamable_http、sse 或 stdio 服务")
}

func checkRecipeMCP(cfg M) error {
	providers := list(cfg["mcp_providers"])
	if len(providers) > 16 || cfg["mcp_providers"] != nil && providers == nil || recipeHasSecrets(providers) {
		return errors.New("MCP 服务不能包含密钥或超过 16 个")
	}
	seen := map[string]bool{}
	for _, raw := range providers {
		spec := obj(raw)
		name := str(spec, "name")
		if !recipeID(name) || seen[name] {
			return errors.New("MCP 服务名无效或重复")
		}
		seen[name] = true
		if _, e := recipeMCPAddress(spec); e != nil {
			return e
		}
		if err := recipeAllowList(spec); err != nil {
			return err
		}
	}
	for _, raw := range list(cfg["tool_configs"]) {
		spec := obj(raw)
		if n := len(list(spec["providers"])); n == 0 || n > 16 {
			return errors.New("工具集需要 1 至 16 项服务")
		}
		if err := recipeBounds(spec, "max_tool_call_turns", 1, 32); err != nil {
			return err
		}
		if err := recipeBounds(spec, "timeout_sec", 1, 600); err != nil {
			return err
		}
		if err := recipeAllowList(spec); err != nil {
			return err
		}
	}
	return nil
}

func recipeAllowList(spec M) error {
	if spec["allow_tools"] == nil {
		return nil
	}
	allowed := list(spec["allow_tools"])
	if allowed == nil || len(allowed) > 128 {
		return errors.New("allow_tools 应为工具名称数组")
	}
	for _, v := range allowed {
		name, _ := v.(string)
		if !mcpName.MatchString(name) {
			return errors.New("allow_tools 包含无效工具名")
		}
	}
	return nil
}

func (s *Service) openRecipeMCP(ctx context.Context, spec M) (*mcpSession, error) {
	if !s.cfg.Tools || !s.owner() {
		return nil, noAccess
	}
	raw, e := recipeMCPAddress(spec)
	if e != nil {
		return nil, e
	}
	key, e := recipeEnv(spec)
	if e != nil {
		return nil, e
	}
	headers := M{}
	if key != "" {
		headers["Authorization"] = "Bearer " + key
	}
	return openMCP(ctx, raw, headers, spec["provider_type"] == "sse")
}

func (s *Service) readRecipeTools(ctx context.Context, spec M, timeout time.Duration) ([]any, error) {
	timed, stop := context.WithTimeout(ctx, timeout)
	defer stop()
	srv, err := s.openRecipeMCP(timed, spec)
	if err != nil {
		return nil, err
	}
	defer srv.cleanup()
	return srv.discover()
}

func (s *Service) recipeTools(ctx context.Context, cfg M) (M, error) {
	if !s.cfg.Tools || !s.owner() {
		return nil, noAccess
	}
	if err := checkRecipeMCP(cfg); err != nil {
		return nil, err
	}
	if err := recipeBounds(cfg, "timeout_sec", 1, 600); err != nil {
		return nil, err
	}
	timeout := time.Duration(recipeInt(cfg, "timeout_sec", 15)) * time.Second
	results := []M{}
	names := map[string][]string{}
	for _, raw := range list(cfg["mcp_providers"]) {
		spec := obj(raw)
		name := str(spec, "name")
		tools, err := s.readRecipeTools(ctx, spec, timeout)
		result := M{"name": name}
		labels := []string{}
		if err != nil {
			result["error"] = err.Error()
		}
		for _, raw := range tools {
			label := str(obj(raw), "name")
			labels = append(labels, label)
			names[label] = append(names[label], name)
		}
		result["tools"] = labels
		results = append(results, result)
	}
	for label, servers := range names {
		if len(servers) < 2 {
			delete(names, label)
		}
	}
	return M{"providers": results, "duplicate_tools": names}, nil
}

func (rt *recipeRuntime) discover(ctx context.Context, cfg M) (*recipeToolset, error) {
	set := &recipeToolset{
		maxTurns:    recipeInt(cfg, "max_tool_call_turns", 5),
		timeout:     time.Duration(recipeInt(cfg, "timeout_sec", 30)) * time.Second,
		origins:     map[string]M{},
		definitions: map[string]M{},
	}
	for _, v := range list(cfg["providers"]) {
		name := v.(string)
		spec := rt.providers[name]
		tools, err := rt.svc.readRecipeTools(ctx, spec, set.timeout)
		if err != nil {
			return nil, fmt.Errorf("%s 读取工具失败：%w", name, err)
		}
		for _, raw := range tools {
			def := obj(raw)
			id := str(def, "name")
			if cfg["allow_tools"] != nil && !slices.Contains(list(cfg["allow_tools"]), any(id)) ||
				spec["allow_tools"] != nil && !slices.Contains(list(spec["allow_tools"]), any(id)) {
				continue
			}
			if set.origins[id] != nil {
				return nil, fmt.Errorf("多个服务提供同名工具 %s，请限制 allow_tools", id)
			}
			set.origins[id] = spec
			set.definitions[id] = def
			set.functions = append(
				set.functions,
				M{
					"type":     "function",
					"function": M{"name": id, "description": def["description"], "parameters": def["inputSchema"]},
				},
			)
		}
	}
	if len(set.functions) < 1 || len(set.functions) > 64 {
		return nil, errors.New("每个工具集请选择 1 至 64 个可用工具")
	}
	return set, nil
}

func (rt *recipeRuntime) invokeTool(ctx context.Context, set *recipeToolset, call M) (M, error) {
	f := obj(call["function"])
	id, name := str(call, "id"), str(f, "name")
	spec := set.origins[name]
	def := set.definitions[name]
	if spec == nil || id == "" || len(id) > 256 || len(str(f, "arguments")) > 65536 || !rt.svc.owner() {
		return nil, noAccess
	}
	var args M
	if json.Unmarshal([]byte(str(f, "arguments")), &args) != nil || args == nil ||
		!validConnectorArgs(obj(def["inputSchema"]), args) {
		return nil, errors.New("MCP 工具参数不符合已确认的定义")
	}
	j := rt.job
	info := M{"tool_name": name, "server": str(spec, "name"), "arguments_text": encode(args)}
	// Reuse the desktop's one-shot approvals. No pending arguments are written
	// into the execution history, traces or event log while awaiting consent.
	prompt, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	allow, err := rt.svc.approve(prompt, info, j.id, true, false, func(m M) error {
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.pending == nil {
			j.pending = map[string]M{}
		}
		j.pending[str(m, "approval_id")] = m
		j.event("等待确认工具调用 " + name)
		return nil
	})
	j.mu.Lock()
	delete(j.pending, str(info, "approval_id"))
	j.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if !allow.allowed || !rt.svc.owner() {
		return nil, errors.New("未允许本次工具调用")
	}
	timed, stop := context.WithTimeout(ctx, set.timeout)
	defer stop()
	srv, err := rt.svc.openRecipeMCP(timed, spec)
	if err != nil {
		return nil, err
	}
	defer srv.cleanup()
	tools, err := srv.discover()
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(tools, func(t any) bool { return encode(t) == encode(def) }) || !rt.svc.owner() {
		return nil, noAccess
	}
	reply, err := srv.rpc("tools/call", M{"name": name, "arguments": args}, false)
	if err != nil || reply["isError"] == true {
		return nil, invalidMCP
	}
	text := encode(reply["content"])
	if strings.TrimSpace(text) == "" || len(text) > 1<<20 {
		return nil, invalidMCP
	}
	return M{"role": "tool", "tool_call_id": id, "content": text}, nil
}
