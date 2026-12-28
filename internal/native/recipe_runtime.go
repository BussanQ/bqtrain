package native

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"bqtrain/internal/recipe"
)

// Only the runtime holds credentials and live model handles. They are never
// written into the editable recipe, execution history or dataset metadata.
type recipeRuntime struct {
	svc       *Service
	job       *recipeJob
	models    map[string]*recipeModel
	providers map[string]M
	tools     map[string]*recipeToolset
}
type recipeModel struct {
	alias, name, quant string
	params             M
	encoder            M
	target             *server
	external           *connection
	slots              chan struct{}
	timeout            time.Duration
	check              bool
}

func recipeBounds(m M, k string, low, high int) error {
	if m[k] != nil && (!recipeTime(m, k) || num(m, k) < low || num(m, k) > high) {
		return fmt.Errorf("%s 应为 %d 至 %d 的整数", k, low, high)
	}
	return nil
}
func recipeEnv(m M) (string, error) {
	name := str(m, "api_key_env")
	if name == "" {
		return "", nil
	}
	if !varName.MatchString(name) {
		return "", errors.New("密钥环境变量名无效")
	}
	key := strings.TrimSpace(os.Getenv(name))
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return "", fmt.Errorf("请先在应用环境中配置 %s", name)
	}
	return key, nil
}

// An editable recipe stores a reference and a visible endpoint, never the
// secret, custom headers or the rest of the owner's connection settings.
func (s *Service) recipeProviders() (M, error) {
	rows, err := providerRows(s.db, " WHERE is_enabled=1 AND api_type='chat_completions' ORDER BY created_at,id")
	if err != nil {
		return nil, err
	}
	providers := []M{}
	for _, p := range rows {
		if p["native"] == true && safeEndpoint(str(p, "base_url")) {
			providers = append(
				providers,
				M{"id": p["id"], "display_name": p["display_name"], "endpoint": p["base_url"], "models": p["models"]},
			)
		}
	}
	return M{"providers": providers}, nil
}

func (s *Service) recipeConnection(provider M, model string) (*connection, error) {
	endpoint := strings.TrimRight(str(provider, "endpoint"), "/")
	if id := str(provider, "bq_provider_id"); id != "" {
		srv, err := s.externalServer(id, model)
		if err != nil {
			return nil, errors.New("无法使用已保存的模型连接，请在「模型与工具」中重新选择")
		}
		saved := srv.external.config
		if saved["api_type"] != "chat_completions" || saved["base_url"] != endpoint {
			return nil, errors.New("已保存的模型连接已变更，请重新选择并核对端点")
		}
		if models := list(saved["models"]); len(models) > 0 && !slices.Contains(models, any(model)) {
			return nil, errors.New("所选模型未在该连接中启用")
		}
		return srv.external, nil
	}
	key, err := recipeEnv(provider)
	if err != nil {
		return nil, err
	}
	return &connection{config: M{"base_url": endpoint}, key: key}, nil
}

func validateRecipeProviders(p *recipe.Plan, cfg M) error {
	for _, raw := range list(cfg["model_providers"]) {
		provider := obj(raw)
		if provider["bq_provider_id"] != nil &&
			(!recipeID(str(provider, "bq_provider_id")) || provider["is_local"] == true || str(provider, "api_key_env") != "") {
			return errors.New("已保存的连接不能同时使用本机模型或环境变量密钥")
		}
		if provider["is_local"] == true {
			continue
		}
		if !safeEndpoint(str(provider, "endpoint")) {
			return fmt.Errorf("%s：%w", str(provider, "name"), invalidServer)
		}
		if name := str(provider, "api_key_env"); name != "" && !varName.MatchString(name) {
			return errors.New("密钥环境变量名无效")
		}
		if k := str(provider, "provider_type"); !slices.Contains(
			[]string{"", "openai", "openai_compatible", "openai-compatible"},
			k,
		) {
			return errors.New("外部模型请配置 OpenAI 兼容端点")
		}
	}
	if err := checkRecipeMCP(cfg); err != nil {
		return err
	}
	for _, column := range p.Columns {
		if column.Kind == "validation" && column.Config["validator_type"] == "remote" {
			params := obj(column.Config["validator_params"])
			if !safeEndpoint(str(params, "endpoint_url")) {
				return fmt.Errorf("%s：%w", column.Name, invalidServer)
			}
			if err := recipeBounds(params, "timeout", 1, 3600); err != nil {
				return err
			}
			if err := recipeBounds(params, "max_retries", 0, 10); err != nil {
				return err
			}
		}
		if column.Tools != nil && !strings.HasPrefix(column.Kind, "llm-") {
			return fmt.Errorf("%s 只有对话模型可以调用工具", column.Name)
		}
		if column.Model == nil {
			continue
		}
		params := obj(column.Model["inference_parameters"])
		for k, maxVal := range map[string]int{"max_parallel_requests": 256, "max_tokens": 1000000, "dimensions": 1048576, "timeout": 86400} {
			if err := recipeBounds(params, k, 1, maxVal); err != nil {
				return err
			}
		}
		for key, limit := range map[string]float64{"temperature": 100, "top_p": 1} {
			if val := params[key]; val != nil {
				if n, ok := val.(float64); !ok || n < 0 || n > limit {
					return fmt.Errorf("%s 的 %s 需要 0 至 %g 之间的数值", column.Name, key, limit)
				}
			}
		}
		if k := str(column.Config, "with_trace"); !slices.Contains(
			[]string{"", "none", "last_message", "all_messages"},
			k,
		) {
			return fmt.Errorf("%s 对话记录类型无效", column.Name)
		}
	}
	return nil
}

func (s *Service) recipeRuntime(job *recipeJob, config M) (*recipeRuntime, error) {
	rt := &recipeRuntime{
		svc:       s,
		job:       job,
		models:    map[string]*recipeModel{},
		providers: map[string]M{},
		tools:     map[string]*recipeToolset{},
	}
	for _, raw := range list(config["mcp_providers"]) {
		m := obj(raw)
		rt.providers[str(m, "name")] = m
	}
	for _, column := range job.plan.Columns {
		if column.Tools != nil && !s.cfg.Tools {
			return nil, errors.New("当前已关闭工具，无法运行带 MCP 的生成列")
		}
		if column.Model == nil {
			continue
		}
		alias := str(column.Model, "alias")
		if rt.models[alias] != nil {
			continue
		}
		params := obj(column.Model["inference_parameters"])
		mdl := &recipeModel{
			alias:  alias,
			name:   str(column.Model, "model"),
			quant:  str(column.Model, "gguf_variant"),
			params: params,
			slots:  make(chan struct{}, min(16, recipeInt(params, "max_parallel_requests", 4))),
			timeout: time.Duration(
				recipeInt(params, "timeout", 300),
			) * time.Second,
			check: column.Model["skip_health_check"] != true,
		}
		if column.Provider["is_local"] != true {
			conn, err := s.recipeConnection(column.Provider, mdl.name)
			if err != nil {
				return nil, err
			}
			mdl.external = conn
		} else if mdl.name == "local:embedding" {
			if column.Kind != "embedding" {
				return nil, errors.New("工作区嵌入模型仅用于向量列")
			}
			mdl.encoder = obj(s.get(embeddingSetting, nil))
			mdl.name = str(mdl.encoder, "id")
			if mdl.name == "" {
				return nil, errors.New("请先在设置中选择并验证嵌入模型")
			}
			if n := num(mdl.params, "dimensions"); n > 0 && n != num(mdl.encoder, "dimensions") {
				return nil, errors.New("本机嵌入列需使用模型的原始向量维度")
			}
			mdl.slots = make(chan struct{}, 1)
		} else if column.Kind == "image" {
			selected := s.selectedMedia("image")
			if selected.id == "" || mdl.name != "local" && mdl.name != selected.id {
				return nil, errors.New("请先在多媒体页面选用对应的图片模型")
			}
			mdl.name = selected.id
			mdl.slots = make(chan struct{}, 1)
		} else {
			id := mdl.name
			if id == "local" {
				id = ""
			}
			s.mu.Lock()
			srv := s.resident(id)
			if srv != nil && (mdl.quant == "" || mdl.quant == srv.q) {
				mdl.name, mdl.quant, mdl.target = srv.id, srv.q, srv
			}
			s.mu.Unlock()
			if mdl.target == nil {
				return nil, fmt.Errorf("请先在模型库加载 %s 所选的本机模型和量化版本", alias)
			}
		}
		rt.models[alias] = mdl
	}
	return rt, nil
}

func (rt *recipeRuntime) prepare(ctx context.Context) error {
	checked := map[string]bool{}
	for _, mdl := range rt.models {
		if mdl.external == nil || !mdl.check {
			continue
		}
		endpoint := str(mdl.external.config, "base_url")
		if checked[endpoint] {
			continue
		}
		checked[endpoint] = true
		// The models endpoint is optional on OpenAI-compatible servers. Do not
		// charge for an extra completion to test connectivity.
		if !rt.svc.owner() {
			return noAccess
		}
		probe, cancel := context.WithTimeout(ctx, min(mdl.timeout, 20*time.Second))
		res, err := mdl.external.request(probe, "/models", nil)
		if res != nil {
			res.Body.Close()
		}
		cancel()
		if err != nil && !errors.Is(err, providerHTTPError(http.StatusNotFound)) &&
			!errors.Is(err, providerHTTPError(http.StatusMethodNotAllowed)) {
			return fmt.Errorf("%s 连接检查失败：%w（不支持模型列表的端点可跳过健康检查）", mdl.alias, err)
		}
	}
	for _, col := range rt.job.plan.Columns {
		if col.Tools == nil {
			continue
		}
		name := str(col.Tools, "tool_alias")
		if rt.tools[name] != nil {
			continue
		}
		tools, err := rt.discover(ctx, col.Tools)
		if err != nil {
			return err
		}
		rt.tools[name] = tools
	}
	return nil
}

func (rt *recipeRuntime) invoke(ctx context.Context, call recipe.Call) (any, M, error) {
	if !rt.svc.owner() {
		return nil, nil, noAccess
	}
	c := call.Column
	rt.job.mu.Lock()
	rt.job.column = c.Name
	rt.job.mu.Unlock()
	if c.Kind == "validation" {
		return rt.validate(ctx, call)
	}
	count := &recipeTokens{}
	ctx = context.WithValue(ctx, recipeTokenKey{}, count)
	defer func() {
		rt.job.mu.Lock()
		defer rt.job.mu.Unlock()
		met := rt.job.measure(c.Name)
		met.Rows++
		if count.Known {
			met.Measured++
			met.Input += count.Input
			met.Output += count.Output
		}
	}()
	mdl := rt.models[str(c.Model, "alias")]
	select {
	case mdl.slots <- struct{}{}:
		defer func() { <-mdl.slots }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	switch c.Kind {
	case "embedding":
		input := call.Row[str(c.Config, "target_column")]
		if _, ok := input.(string); !ok {
			input = encode(input)
		}
		if mdl.encoder != nil {
			text := input.(string)
			if len(text) > 32768 || strings.TrimSpace(text) == "" {
				return nil, nil, errors.New("嵌入输入需为非空文本，最长 32 KiB")
			}
			timed, stop := context.WithTimeout(ctx, mdl.timeout)
			defer stop()
			vectors, e := rt.svc.encodeTexts(timed, mdl.encoder, []string{text})
			rt.record(mdl, nil, e)
			if e != nil {
				return nil, nil, e
			}
			out := make([]float32, len(vectors[0])/4)
			for i := range out {
				out[i] = math.Float32frombits(binary.LittleEndian.Uint32(vectors[0][4*i:]))
			}
			return out, nil, nil
		}
		req := M{"input": input, "encoding_format": "float"}
		if n := mdl.params["dimensions"]; n != nil {
			req["dimensions"] = n
		}
		response, err := rt.request(ctx, mdl, "/embeddings", req)
		if err != nil {
			return nil, nil, err
		}
		data := list(response["data"])
		if len(data) != 1 {
			return nil, nil, badReply
		}
		vector := list(obj(data[0])["embedding"])
		if len(vector) == 0 || num(req, "dimensions") > 0 && num(req, "dimensions") != len(vector) {
			return nil, nil, badReply
		}
		for _, n := range vector {
			if _, ok := n.(float64); !ok {
				return nil, nil, badReply
			}
		}
		return vector, nil, nil
	case "image":
		img, err := rt.image(ctx, mdl, call)
		rt.record(mdl, nil, err)
		return img, nil, err
	default:
		return rt.chat(ctx, mdl, call)
	}
}

func (rt *recipeRuntime) record(mdl *recipeModel, reply M, err error) {
	j := rt.job
	j.mu.Lock()
	defer j.mu.Unlock()
	u := j.usage[mdl.alias]
	if u == nil {
		u = &recipeUsage{Model: mdl.name}
		j.usage[mdl.alias] = u
	}
	if err != nil {
		u.Failed++
		return
	}
	u.Success++
	used := obj(reply["usage"])
	u.Input += max(num(used, "prompt_tokens"), num(used, "input_tokens"))
	u.Output += max(num(used, "completion_tokens"), num(used, "output_tokens"))
}

func (rt *recipeRuntime) request(ctx context.Context, mdl *recipeModel, path string, body M) (reply M, err error) {
	if !rt.svc.owner() {
		return nil, noAccess
	}
	ctx, cancel := context.WithTimeout(ctx, mdl.timeout)
	defer cancel()
	defer func() {
		rt.record(mdl, reply, err)
		if tally, ok := ctx.Value(recipeTokenKey{}).(*recipeTokens); ok && err == nil {
			used := obj(reply["usage"])
			if used["prompt_tokens"] != nil || used["input_tokens"] != nil || used["completion_tokens"] != nil ||
				used["output_tokens"] != nil {
				tally.Known = true
				tally.Input += max(num(used, "prompt_tokens"), num(used, "input_tokens"))
				tally.Output += max(num(used, "completion_tokens"), num(used, "output_tokens"))
			}
		}
	}()
	if mdl.external == nil {
		if mdl.target == nil {
			return nil, errors.New("请为图像与对话配置不同的模型别名")
		}
		return rt.svc.requestResident(ctx, mdl.target, mdl.name, mdl.quant, "/v1"+path, body)
	}
	body["model"] = mdl.name
	res, err := mdl.external.request(ctx, path, body)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return mdl.external.json(res.Body)
}

func (rt *recipeRuntime) image(ctx context.Context, mdl *recipeModel, call recipe.Call) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, mdl.timeout)
	defer cancel()
	req := M{"model": mdl.name, "prompt": call.Prompt}
	for _, key := range []string{"width", "height", "steps", "seed", "guidance", "negative_prompt"} {
		if v := mdl.params[key]; v != nil {
			req[key] = v
		}
		if v := call.Column.Config[key]; v != nil {
			req[key] = v
		}
	}
	refs, err := recipeImages(call)
	if err != nil {
		return "", err
	}
	if len(refs) > 0 {
		req["reference_images"] = refs
	}
	if err = validateVisual("image", req); err != nil {
		return "", err
	}
	var b []byte
	if mdl.external == nil {
		b, err = rt.svc.recipeImage(ctx, req)
	} else {
		var images [][]byte
		images, err = mdl.external.generateImages(ctx, req)
		if err == nil {
			b, _, _, err = renderMediaPNG(images[0])
		}
	}
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b), nil
}

func (rt *recipeRuntime) validate(ctx context.Context, call recipe.Call) (any, M, error) {
	cfg := call.Column.Config
	params := obj(cfg["validator_params"])
	data := M{}
	for _, name := range list(cfg["target_columns"]) {
		key := name.(string)
		data[key] = call.Row[key]
	}
	client := connection{config: M{"base_url": str(params, "endpoint_url")}}
	timeout := time.Duration(recipeInt(params, "timeout", 30)) * time.Second
	for attempt := 0; ; attempt++ {
		if !rt.svc.owner() {
			return nil, nil, noAccess
		}
		timed, stop := context.WithTimeout(ctx, timeout)
		res, err := client.request(timed, "", M{"data": []M{data}})
		if err == nil {
			b, e := client.json(res.Body)
			res.Body.Close()
			stop()
			if e != nil {
				return nil, nil, e
			}
			if call.Column.Schema != nil && call.Column.Schema.Validate(b) != nil {
				return nil, nil, errors.New("校验器返回值不符合 JSON Schema")
			}
			results := list(b["data"])
			if len(results) != 1 {
				return nil, nil, badReply
			}
			row := obj(results[0])
			if _, ok := row["is_valid"].(bool); !ok {
				return nil, nil, badReply
			}
			return row, nil, nil
		}
		stop()
		if attempt >= num(params, "max_retries") {
			return nil, nil, err
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After((250 * time.Millisecond) << min(attempt, 5)):
		}
	}
}
