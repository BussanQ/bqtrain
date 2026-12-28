package native

import (
	"slices"
	"strings"
)

type connectorInfo struct {
	id, name, category, description, target, docs string
}

var connectorCatalog = []connectorInfo{
	{
		"discord",
		"Discord",
		"消息",
		"读取机器人可访问的频道和消息。",
		"https://discord.com/api/v10",
		"https://docs.discord.com/developers/quick-start/getting-started",
	},
	{
		"telegram",
		"Telegram",
		"消息",
		"查看发给机器人的近期消息，按确认回复。",
		"https://api.telegram.org",
		"https://core.telegram.org/bots/features#botfather",
	},
	{
		"slack",
		"Slack",
		"消息",
		"搜索工作区频道和消息，可选消息与文件权限。",
		"https://mcp.slack.com/mcp",
		"https://docs.slack.dev/ai/slack-mcp-server",
	},
	{"notion", "Notion", "办公", "检索工作区并处理页面、数据库。", "https://mcp.notion.com/mcp", "https://developers.notion.com/docs/mcp"},
	{
		"github",
		"GitHub",
		"开发",
		"检索代码和管理议题、拉取请求。",
		"https://api.githubcopilot.com/mcp/",
		"https://github.com/github/github-mcp-server",
	},
	{
		"huggingface",
		"Hugging Face",
		"开发",
		"查找模型、数据集、论文和演示项目。",
		"https://huggingface.co/mcp?login",
		"https://huggingface.co/docs/hub/en/hf-mcp-server",
	},
	{
		"canva",
		"Canva",
		"设计",
		"查找和编辑设计。",
		"https://mcp.canva.com/mcp",
		"https://www.canva.dev/docs/connect/canva-mcp-server-setup/",
	},
	{
		"dropbox",
		"Dropbox",
		"办公",
		"浏览和检索云端文件，读取文件元数据。",
		"https://api.dropboxapi.com/2",
		"https://developers.dropbox.com/oauth-guide",
	},
	{
		"gmail",
		"Gmail",
		"Google",
		"按条件查找邮件、查看线程并管理草稿。",
		"https://gmail.googleapis.com/gmail/v1/users/me",
		"https://developers.google.com/workspace/gmail/api/guides",
	},
	{
		"google-drive",
		"Google Drive",
		"Google",
		"查找和查看文件、导出工作区文档。",
		"https://www.googleapis.com/drive/v3",
		"https://developers.google.com/workspace/drive/api/guides/about-sdk",
	},
	{
		"google-calendar",
		"Google Calendar",
		"Google",
		"查看日历和活动。",
		"https://www.googleapis.com/calendar/v3",
		"https://developers.google.com/workspace/calendar/api/guides/overview",
	},
	{
		"google-sheets",
		"Google Sheets",
		"Google",
		"读取表格区域，写入单元格和追加行。",
		"https://sheets.googleapis.com/v4/spreadsheets",
		"https://developers.google.com/workspace/sheets/api/guides/concepts",
	},
	{
		"google-docs",
		"Google Docs",
		"Google",
		"读取文档、插入文字和批量编辑。",
		"https://docs.googleapis.com/v1/documents",
		"https://developers.google.com/workspace/docs/api/concepts/document",
	},
	{
		"google-slides",
		"Google Slides",
		"Google",
		"读取演示文稿并应用编辑操作。",
		"https://slides.googleapis.com/v1/presentations",
		"https://developers.google.com/workspace/slides/api/guides/overview",
	},
	{
		"hubspot",
		"HubSpot",
		"业务",
		"查询联系人、公司和交易。",
		"https://mcp.hubspot.com",
		"https://developers.hubspot.com/docs/build-with-ai/remote-mcp-server",
	},
	{"zapier", "Zapier", "业务", "调用已经配置的跨应用操作。", "https://mcp.zapier.com/api/v1/connect", "https://zapier.com/mcp"},
	{
		"atlassian",
		"Atlassian",
		"办公",
		"查找 Jira 议题和 Confluence 页面。",
		"https://mcp.atlassian.com/v2/mcp",
		"https://support.atlassian.com/atlassian-rovo-mcp-server/",
	},
	{
		"airtable",
		"Airtable",
		"办公",
		"访问数据表和更新记录。",
		"https://mcp.airtable.com/mcp",
		"https://support.airtable.com/docs/using-the-airtable-mcp-server",
	},
	{
		"intercom",
		"Intercom",
		"消息",
		"查询客户和支持对话。",
		"https://mcp.intercom.com/mcp",
		"https://developers.intercom.com/docs/guides/mcp",
	},
	{
		"webflow",
		"Webflow",
		"设计",
		"管理网站和内容集合。",
		"https://mcp.webflow.com/mcp",
		"https://developers.webflow.com/mcp/reference/overview",
	},
	{"stripe", "Stripe", "业务", "查看客户、支付和账单资料。", "https://mcp.stripe.com", "https://docs.stripe.com/mcp"},
	{
		"supabase",
		"Supabase",
		"开发",
		"使用获准的项目和数据库工具。",
		"https://mcp.supabase.com/mcp",
		"https://supabase.com/docs/guides/getting-started/mcp",
	},
	{
		"posthog",
		"PostHog",
		"开发",
		"查询分析数据、功能开关和错误。",
		"https://mcp.posthog.com/mcp",
		"https://posthog.com/docs/model-context-protocol",
	},
	{"linear", "Linear", "办公", "查询项目进度并处理议题。", "https://mcp.linear.app/mcp", "https://linear.app/docs/mcp"},
	{
		"monday",
		"monday.com",
		"办公",
		"查找工作看板、记录和字段。",
		"https://mcp.monday.com/mcp",
		"https://support.monday.com/hc/en-us/articles/28588158981266",
	},
	{
		"clickup",
		"ClickUp",
		"办公",
		"跟踪任务、文档和评论。",
		"https://mcp.clickup.com/mcp",
		"https://developer.clickup.com/docs/connect-an-ai-assistant-to-clickups-mcp-server",
	},
}

func knownConnector(id string) connectorInfo {
	for _, item := range connectorCatalog {
		if item.id == id {
			return item
		}
	}
	return connectorInfo{}
}
func (c connectorInfo) native() bool {
	return c.category == "Google" || slices.Contains([]string{"dropbox", "telegram", "discord"}, c.id)
}
func (c connectorInfo) token() bool {
	return slices.Contains([]string{"telegram", "discord", "github"}, c.id)
}

func catalogConnectorRows() []M {
	rows := []M{}
	for _, info := range connectorCatalog {
		row := M{
			"id":          info.id,
			"name":        info.name,
			"category":    info.category,
			"description": info.description,
			"url":         info.target,
			"docs_url":    info.docs,
			"auth":        "oauth",
			"direct":      info.native(),
		}
		if info.token() {
			row["auth"], row["token_header"], row["token_prefix"] = "token", "Authorization", "Bearer "
			switch info.id {
			case "discord":
				row["token_prefix"], row["token_hint"], row["token_url"] = "Bot ", "机器人令牌", "https://discord.com/developers/applications"
			case "github":
				row["token_hint"], row["token_url"] = "个人访问令牌", "https://github.com/settings/tokens"
			case "telegram":
				row["token_prefix"], row["token_hint"], row["token_url"] = "Bot ", "BotFather 提供的机器人令牌", "https://t.me/BotFather"
			}
		}
		if info.category == "Google" {
			row["scopes"] = googleGrants(info.id)
		}
		if info.category == "Google" || slices.Contains([]string{"dropbox", "slack", "hubspot"}, info.id) {
			row["needs_client"] = true
			row["client_hint"] = "使用你在该服务注册的 OAuth 应用，检查回调地址和申请的权限。"
		}
		rows = append(rows, row)
	}
	return rows
}

func googleGrants(id string) []string {
	suffixes := map[string][]string{
		"gmail":           {"gmail.readonly", "gmail.compose"},
		"google-drive":    {"drive.readonly"},
		"google-calendar": {"calendar.readonly"},
		"google-docs":     {"documents"},
		"google-sheets":   {"spreadsheets"},
		"google-slides":   {"presentations"},
	}
	scopes := []string{}
	for _, name := range suffixes[id] {
		scopes = append(scopes, "https://www.googleapis.com/auth/"+name)
	}
	return scopes
}
func slackGrants(cfg M) []string {
	permissions := list(cfg["slack_permissions"])
	scopes := []string{"channels:read", "channels:history", "users:read", "search:read.public"}
	for _, v := range permissions {
		switch v {
		case "private":
			scopes = append(scopes, "groups:read", "groups:history", "search:read.private")
		case "messages":
			scopes = append(
				scopes,
				"im:read",
				"im:history",
				"mpim:read",
				"mpim:history",
				"search:read.im",
				"search:read.mpim",
			)
		case "upload":
			scopes = append(scopes, "files:write")
		case "send":
			scopes = append(scopes, "chat:write")
		}
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
}
func cleanScopes(items []any) []string {
	scopes := []string{}
	for _, v := range items {
		if s, ok := v.(string); ok {
			scopes = append(scopes, strings.Fields(s)...)
		}
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
}
