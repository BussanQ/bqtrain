package native

import (
	"errors"
	"net/http"
	"strings"
)

var providerPresets = []struct{ kind, name, base string }{
	{"openai", "OpenAI", "https://api.openai.com/v1"},
	{"anthropic", "Anthropic", "https://api.anthropic.com/v1"},
	{"gemini", "Google Gemini", "https://generativelanguage.googleapis.com/v1beta/openai"},
	{"deepseek", "DeepSeek", "https://api.deepseek.com/v1"},
	{"qwen", "通义千问", "https://dashscope.aliyuncs.com/compatible-mode/v1"},
	{"qwencloud", "Qwen Cloud", "https://maas.qwencloudapi.com/compatible-mode/v1"},
	{"openrouter", "OpenRouter", "https://openrouter.ai/api/v1"},
	{"zai", "Z.ai", "https://api.z.ai/api/paas/v4"},
	{"kimi", "Moonshot AI / Kimi", "https://api.moonshot.ai/v1"},
	{"mistral", "Mistral AI", "https://api.mistral.ai/v1"},
	{"minimax", "MiniMax", "https://api.minimax.io/v1"},
	{"xai", "xAI", "https://api.x.ai/v1"},
	{"nvidia", "NVIDIA NIM", "https://integrate.api.nvidia.com/v1"},
	{"perplexity", "Perplexity", "https://api.perplexity.ai"},
	{"cohere", "Cohere", "https://api.cohere.ai/compatibility/v1"},
	{"vercel", "Vercel AI Gateway", "https://ai-gateway.vercel.sh/v1"},
	{"azure", "Azure OpenAI", ""},
	{"bedrock", "Amazon Bedrock", "https://bedrock-runtime.us-east-1.amazonaws.com/openai/v1"},
	{"opencode", "OpenCode Zen", "https://opencode.ai/inference/v1"},
	{"opencode_go", "OpenCode Go", "https://opencode.ai/inference/go/v1"},
	{"huggingface", "Hugging Face", "https://router.huggingface.co/v1"},
	{"vllm", "vLLM", "http://127.0.0.1:8000/v1"},
	{"ollama", "Ollama", "http://localhost:11434/v1"},
	{"llama_cpp", "llama.cpp", "http://127.0.0.1:8080/v1"},
	{"bqtrain", "BQTrain", "http://127.0.0.1:8110/v1"},
	{"lemonade", "Lemonade", "http://127.0.0.1:8000/api/v1"},
	{"typesafe", "TypeSafe", "https://api.typesafe.ai/v1"},
	{"liquid", "Liquid AI", "https://api.liquid.ai/decisions/v1"},
	{"custom", "自定义兼容接口", ""},
}
var providerKeyPage = map[string]string{
	"openai":      "https://platform.openai.com/api-keys",
	"anthropic":   "https://platform.claude.com/settings/keys",
	"gemini":      "https://aistudio.google.com/apikey",
	"deepseek":    "https://platform.deepseek.com/api_keys",
	"qwen":        "https://bailian.console.aliyun.com/",
	"qwencloud":   "https://home.qwencloud.com/api-keys",
	"openrouter":  "https://openrouter.ai/settings/keys",
	"zai":         "https://z.ai/manage-apikey/apikey-list",
	"kimi":        "https://platform.kimi.ai/console/api-keys",
	"mistral":     "https://console.mistral.ai/api-keys",
	"minimax":     "https://platform.minimax.io/user-center/basic-information/interface-key",
	"xai":         "https://console.x.ai/team/default/api-keys",
	"nvidia":      "https://build.nvidia.com/settings/api-keys",
	"perplexity":  "https://console.perplexity.ai/project/keys",
	"cohere":      "https://dashboard.cohere.com/api-keys",
	"vercel":      "https://vercel.com/ai-gateway",
	"azure":       "https://portal.azure.com/",
	"bedrock":     "https://console.aws.amazon.com/bedrock/",
	"opencode":    "https://opencode.ai/auth",
	"opencode_go": "https://opencode.ai/auth",
	"huggingface": "https://huggingface.co/settings/tokens",
}

type delegatedProvider struct{ kind, name, base, protocol, auth string }

var delegatedProviders = []delegatedProvider{
	{"openai_codex", "ChatGPT", "https://api.openai.com/v1", "responses", "chatgpt_oauth"},
	{"github_copilot", "GitHub Copilot", "https://github.com", "chat_completions", "github_oauth"},
	{"claude_agent", "Claude Code", "http://127.0.0.1/claude-code", "chat_completions", "claude_agent"},
}

func delegated(kind string) delegatedProvider {
	for _, p := range delegatedProviders {
		if p.kind == kind {
			return p
		}
	}
	return delegatedProvider{}
}
func (s *Service) providerRegistry(r *http.Request) []M {
	rows := []M{}
	if s.member == nil && !location(r.Context()).Remote && r.URL.Query().Get("include_oauth") != "false" {
		for _, item := range delegatedProviders {
			models, extra := []string{}, []string{}
			if item.kind == "claude_agent" {
				models, extra = claudeAliases[:3], claudeAliases[3:]
				if s.developer.claudeDisabled.Load() && r.URL.Query().Get("include_hidden") != "true" {
					continue
				}
			}
			rows = append(
				rows,
				M{
					"provider_type":      item.kind,
					"display_name":       item.name,
					"base_url":           item.base,
					"api_type":           item.protocol,
					"model_ids_editable": item.kind == "claude_agent",
					"extra_models":       extra,
					"available_but_off":  item.kind == "claude_agent" && s.developer.claudeDisabled.Load(),
					"base_url_editable":  false,
					"auth_kind":          item.auth,
					"default_models":     models,
					"native":             true,
					"local_account":      true,
				},
			)
		}
	}
	for _, p := range providerPresets {
		protocol := "chat_completions"
		if p.kind == "liquid" {
			protocol = "systemone"
		}
		category := "云端服务"
		if strings.HasPrefix(p.base, "http://") || p.kind == "custom" {
			category = "本地和自定义"
		}
		if p.kind == "liquid" {
			category = "结构化决策"
		}
		rows = append(
			rows,
			M{
				"provider_type":      p.kind,
				"display_name":       p.name,
				"category":           category,
				"base_url":           p.base,
				"api_type":           protocol,
				"api_key_url":        providerKeyPage[p.kind],
				"model_ids_editable": true,
				"base_url_editable":  true,
				"auth_kind":          "api_key",
				"default_models":     []string{},
				"native":             true,
			},
		)
	}
	return rows
}

func validateDelegatedProvider(p M, item delegatedProvider, m M) error {
	if p["base_url"] != item.base || p["api_type"] != item.protocol || len(obj(p["extra_headers"])) > 0 ||
		p["shared"] == true ||
		m["encrypted_api_key"] != nil ||
		m["clear_api_key"] != nil {
		return errors.New("账户提供商使用固定服务地址、独立授权和当前用户会话")
	}
	for _, k := range []string{"manual_models", "available_image_models", "image_models", "available_video_models", "video_models"} {
		if len(list(p[k])) > 0 && (k != "manual_models" || item.kind != "claude_agent") {
			return errors.New("此账户仅支持已授权的对话模型")
		}
	}
	if item.kind == "github_copilot" {
		client := strings.TrimSpace(str(p, "oauth_client_id"))
		if client == "" || len(client) > 128 || !mcpName.MatchString(client) {
			return errors.New("请填写已开启设备授权流程的 GitHub 应用客户端 ID")
		}
	}
	if item.kind == "claude_agent" {
		for _, k := range []string{"models", "manual_models", "available_models"} {
			for _, v := range list(p[k]) {
				id, _ := v.(string)
				if !validClaudeModel(id) {
					return errors.New("请填写受支持的 Claude Code 别名或以 claude- 开头的模型 ID")
				}
			}
		}
		if len(list(p["models"]))+len(list(p["manual_models"])) == 0 {
			return errors.New("请至少选择一个 Claude Code 模型")
		}
		if num(p, "max_output_tokens") > 128000 {
			return errors.New("Claude Code 输出上限不能超过 128000")
		}
	}
	return nil
}
