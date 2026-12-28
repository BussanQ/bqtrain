package agentcli

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

type object = map[string]any
type Profile struct {
	Program     string            `json:"program"`
	Args        []string          `json:"args"`
	Environment map[string]string `json:"environment"`
	Files       map[string]string `json:"files"`
	Remove      []string          `json:"-"`
}

func renderJSON(value any) string { data, _ := json.Marshal(value); return string(data) }
func (p *Profile) file(name string, value object) error {
	var data []byte
	var err error
	switch filepath.Ext(name) {
	case ".toml":
		data, err = toml.Marshal(value)
	case ".yaml":
		data, err = yaml.Marshal(value)
	default:
		data, err = json.MarshalIndent(value, "", "  ")
	}
	if err == nil {
		p.Files[name] = string(data)
	}
	return err
}

const (
	clientToken = "BQTRAIN_CLIENT_TOKEN"
	clientURL   = "BQTRAIN_CLIENT_URL"
	clientModel = "BQTRAIN_CLIENT_MODEL"
)

func (o Options) Profile(home, self, endpoint, token string) (Profile, error) {
	var p Profile
	if e := o.Validate(); e != nil {
		return p, e
	}
	app, _ := Find(o.Agent)
	model := o.Model
	if model == "" {
		model = "bqtrain-model"
	}
	if endpoint == "" || token == "" {
		return p, errors.New("客户端参数不完整")
	}
	root := strings.TrimSuffix(endpoint, "/v1")
	ctx := o.Context
	if ctx == 0 {
		ctx = 32768
	}
	maxTokens := o.Output
	if maxTokens == 0 {
		maxTokens = min(8192, ctx/4)
	}
	vars := map[string]string{clientToken: token, clientURL: endpoint, clientModel: model}
	p = Profile{
		Program:     app.Command,
		Environment: vars,
		Files:       map[string]string{},
		Args:        []string{},
		Remove:      []string{"BQTRAIN_API_KEY", "BQTRAIN_BASE_URL"},
	}
	if o.Delegate && app.Key != "opencode" {
		// The parent keeps its provider and account. The delegate exposes only
		// a single text-generation tool over its private stdin/stdout stream.
		switch app.Key {
		case "claude":
			spec := object{"mcpServers": object{"bqtrain": object{"command": self, "args": []string{"agent-tool"}}}}
			p.Args = append(p.Args, "--mcp-config", renderJSON(spec))
		case "codex":
			for _, assignment := range []string{"command=" + strconv.Quote(self), `args=["agent-tool"]`, `env_vars=["BQTRAIN_CLIENT_TOKEN","BQTRAIN_CLIENT_URL","BQTRAIN_CLIENT_MODEL"]`} {
				p.Args = append(p.Args, "-c", "mcp_servers.bqtrain."+assignment)
			}
		default:
			return p, errors.New("不支持此委派方式")
		}
		p.Args = append(p.Args, o.Passthrough...)
		return p, nil
	}
	modelRow := object{
		"id":            model,
		"name":          model,
		"contextWindow": ctx,
		"maxTokens":     maxTokens,
		"reasoning":     o.Reasoning == "on",
		"input":         []string{"text"},
	}
	switch app.Key {
	case "claude":
		p.Remove = append(
			p.Remove,
			"ANTHROPIC_API_KEY",
			"CLAUDE_CODE_OAUTH_TOKEN",
			"ANTHROPIC_UNIX_SOCKET",
			"CLAUDE_CODE_USE_BEDROCK",
			"CLAUDE_CODE_USE_VERTEX",
			"CLAUDE_CODE_USE_FOUNDRY",
		)
		vars["CLAUDE_CONFIG_DIR"] = home
		vars["ANTHROPIC_BASE_URL"], vars["ANTHROPIC_AUTH_TOKEN"] = root, token
		vars["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		vars["CLAUDE_CODE_DISABLE_EXPERIMENTAL_BETAS"] = "1"
		vars["CLAUDE_CODE_MAX_OUTPUT_TOKENS"] = strconv.Itoa(maxTokens)
		for _, k := range []string{"ANTHROPIC_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "CLAUDE_CODE_SUBAGENT_MODEL"} {
			vars[k] = model
		}
		p.Args = append(p.Args, "--model", model)
	case "codex":
		p.Remove = append(p.Remove, "OPENAI_API_KEY", "OPENAI_BASE_URL", "CODEX_API_KEY", "CODEX_ACCESS_TOKEN")
		vars["CODEX_HOME"] = home
		provider := object{
			"name":                 "BQTrain",
			"wire_api":             "responses",
			"base_url":             endpoint,
			"env_key":              clientToken,
			"requires_openai_auth": false,
			"supports_websockets":  false,
		}
		cfg := object{
			"model":                    model,
			"model_provider":           "bqtrain",
			"model_context_window":     ctx,
			"model_providers":          object{"bqtrain": provider},
			"web_search":               "disabled",
			"disable_response_storage": true,
		}
		if o.Effort != "" {
			cfg["model_reasoning_effort"] = o.Effort
		}
		if e := p.file("config.toml", cfg); e != nil {
			return p, e
		}
	case "vscode":
		cfg := []object{
			{
				"name":    "BQTrain",
				"vendor":  "customendpoint",
				"apiKey":  token,
				"apiType": "chat-completions",
				"models": []object{
					{
						"id":              model,
						"name":            model,
						"url":             endpoint + "/chat/completions",
						"maxInputTokens":  ctx - maxTokens,
						"maxOutputTokens": maxTokens,
						"toolCalling":     true,
						"vision":          false,
					},
				},
			},
		}
		p.Files["User/chatLanguageModels.json"] = renderJSON(cfg)
		p.Args = append(p.Args, "--user-data-dir", home, "--wait")
	case "opencode":
		provider := object{
			"npm":     "@ai-sdk/openai-compatible",
			"name":    "BQTrain",
			"options": object{"baseURL": endpoint, "apiKey": "{env:" + clientToken + "}"},
			"models":  object{model: object{"name": model, "limit": object{"context": ctx, "output": maxTokens}}},
		}
		cfg := object{"provider": object{"bqtrain": provider}}
		if o.Delegate {
			cfg["agent"] = object{
				"bqtrain": object{
					"mode":        "subagent",
					"description": "Answer a delegated question using the paired local model.",
					"model":       "bqtrain/" + model,
					"permission":  object{"*": "deny"},
				},
			}
		} else {
			cfg["model"] = "bqtrain/" + model
			cfg["small_model"] = cfg["model"]
			vars["OPENCODE_CONFIG_DIR"] = home
			vars["XDG_DATA_HOME"] = filepath.Join(home, "data")
			vars["XDG_STATE_HOME"] = filepath.Join(home, "state")
			vars["XDG_CONFIG_HOME"] = filepath.Join(home, "config")
			p.Args = append(p.Args, "--model", "bqtrain/"+model)
		}
		vars["OPENCODE_CONFIG_CONTENT"] = renderJSON(cfg)
	case "pi":
		vars["PI_CODING_AGENT_DIR"] = home
		provider := object{
			"baseUrl": endpoint,
			"api":     "openai-completions",
			"apiKey":  clientToken,
			"models":  []object{modelRow},
			"compat":  object{"supportsStore": false, "supportsDeveloperRole": false, "maxTokensField": "max_tokens"},
		}
		if e := p.file("models.json", object{"providers": object{"bqtrain": provider}}); e != nil {
			return p, e
		}
		p.Args = append(p.Args, "--provider", "bqtrain", "--model", model)
	case "openclaw":
		vars["OPENCLAW_STATE_DIR"] = home
		vars["OPENCLAW_CONFIG_PATH"] = filepath.Join(home, "openclaw.json")
		vars["OPENCLAW_LOAD_SHELL_ENV"] = "0"
		provider := object{
			"baseUrl": endpoint,
			"api":     "openai-completions",
			"apiKey":  "+clientToken+",
			"models":  []object{modelRow},
		}
		cfg := object{
			"models": object{"mode": "replace", "providers": object{"bqtrain": provider}},
			"agents": object{
				"defaults": object{
					"model":     object{"primary": "bqtrain/" + model},
					"workspace": filepath.Join(home, "workspace"),
				},
			},
		}
		if e := p.file("openclaw.json", cfg); e != nil {
			return p, e
		}
		if len(o.Passthrough) == 0 {
			p.Args = append(p.Args, "tui", "--local")
		}
	case "hermes":
		vars["HERMES_HOME"] = home
		vars["OPENAI_BASE_URL"], vars["OPENAI_API_KEY"] = endpoint, token
		provider := object{"name": "BQTrain", "api": endpoint, "key_env": clientToken}
		cfg := object{
			"model":     object{"default": model, "provider": "bqtrain", "context_length": ctx, "base_url": endpoint},
			"providers": object{"bqtrain": provider},
		}
		if e := p.file("config.yaml", cfg); e != nil {
			return p, e
		}
		p.Args = append(p.Args, "--provider", "bqtrain", "--model", model)
	case "vibe":
		vars["VIBE_HOME"], vars["VIBE_ACTIVE_MODEL"] = home, "bqtrain"
		vars["VIBE_ENABLE_TELEMETRY"], vars["VIBE_ENABLE_UPDATE_CHECKS"] = "false", "false"
		cfg := object{
			"active_model": "bqtrain",
			"providers": []object{
				{"name": "bqtrain", "api_base": endpoint, "api_style": "openai", "api_key_env_var": clientToken},
			},
			"models": []object{
				{"name": model, "provider": "bqtrain", "alias": "bqtrain", "auto_compact_threshold": ctx - maxTokens},
			},
		}
		if e := p.file("config.toml", cfg); e != nil {
			return p, e
		}
	case "dsh":
		vars["DSH_HOME"], vars["DSH_TELEMETRY_DISABLED"] = home, "1"
		vars["DEEPSEEK_BASE_URL"], vars["DEEPSEEK_API_KEY"] = root, token
		p.Args = append(p.Args, "--model", model)
	case "antigravity":
		vars["GOOGLE_GEMINI_BASE_URL"], vars["GEMINI_API_KEY"] = root, token
		vars["GEMINI_CLI_HOME"] = home
		p.Args = append(p.Args, "--model", model)
	}
	p.Args = append(p.Args, o.Passthrough...)
	return p, nil
}

func (o Options) PreviewProfile() (Profile, error) {
	return o.Profile("<BQTrain profile>", "bqtraind", "http://127.0.0.1:<port>/v1", "<temporary token>")
}
