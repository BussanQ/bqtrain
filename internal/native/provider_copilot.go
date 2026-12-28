package native

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	copilot "github.com/microsoft/copilot-sdk/go/v2"
	"github.com/microsoft/copilot-sdk/go/v2/rpc"
)

// Use the supported Copilot SDK with the user token issued to BQTrain.
// Use a private empty configuration and working directory. The chat
// provider is never a route into the workspace, host terminal or editor.
func (c connection) copilot(ctx context.Context, run func(*copilot.Client, string) error) error {
	exe, e := exec.LookPath("copilot")
	if e != nil || !filepath.IsAbs(exe) {
		return errors.New("请先安装官方 GitHub Copilot CLI 并将 copilot 加入 PATH")
	}
	dir, e := os.MkdirTemp("", "bqtrain-copilot-*")
	if e != nil {
		return e
	}
	defer os.RemoveAll(dir)
	env := []string{
		"HOME=" + dir,
		"USERPROFILE=" + dir,
		"XDG_CONFIG_HOME=" + dir,
		"COPILOT_HOME=" + dir,
		"COPILOT_CLI_DISABLE_TELEMETRY=1",
		"TMPDIR=" + dir,
		"TEMP=" + dir,
		"TMP=" + dir,
	}
	for _, k := range []string{"PATH", "LANG", "SystemRoot", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	off := false
	client := copilot.NewClient(&copilot.ClientOptions{
		Runtime: copilot.SpawnedStdioConnection{Path: exe, WorkingDirectory: dir, BaseDirectory: dir, Env: env},
		GitHub:  copilot.ClientGitHubOptions{Token: c.key, UseLoggedInUser: &off},
	})
	defer client.Stop()
	if e = client.Start(ctx); e != nil {
		return errors.New("无法启动 Copilot CLI，请检查已安装版本和授权")
	}
	return run(client, dir)
}
func (c connection) copilotModels(ctx context.Context) ([]any, error) {
	rows := []any{}
	e := c.copilot(ctx, func(client *copilot.Client, _ string) error {
		models, e := client.ListModels(ctx)
		if e != nil {
			return errors.New("无法读取 Copilot 模型，请检查账户套餐和 OAuth 应用权限")
		}
		for _, m := range models {
			row := M{"id": m.ID, "name": m.Name}
			if limits := m.Capabilities.Limits; limits != nil {
				if limits.MaxContextWindowTokens != nil {
					row["context_length"] = float64(*limits.MaxContextWindowTokens)
				}
				if limits.MaxOutputTokens != nil {
					row["max_output_tokens"] = float64(*limits.MaxOutputTokens)
				}
			}
			if supports := m.Capabilities.Supports; supports != nil {
				if supports.Vision != nil {
					row["vision"] = *supports.Vision
				}
				if supports.ToolCalls != nil {
					row["tools"] = *supports.ToolCalls
				}
			}
			if m.Billing != nil && m.Billing.Multiplier != nil {
				row["multiplier"] = *m.Billing.Multiplier
			}
			if !strings.Contains(encode(row), c.key) {
				rows = append(rows, row)
			}
		}
		return nil
	})
	return rows, e
}
func (c connection) copilotUsage(ctx context.Context) (M, error) {
	result := M{}
	err := c.copilot(ctx, func(client *copilot.Client, _ string) error {
		quota, e := client.RPC.Account.GetQuota(ctx, &rpc.AccountGetQuotaRequest{})
		if e != nil {
			return errors.New("当前 Copilot 账户未返回用量")
		}
		for name, item := range quota.QuotaSnapshots {
			if strings.Contains(name, c.key) {
				continue
			}
			result[name] = M{
				"unlimited":         item.IsUnlimitedEntitlement,
				"used":              item.UsedRequests,
				"total":             item.EntitlementRequests,
				"remaining_percent": item.RemainingPercentage,
				"reset_at":          item.ResetDate,
			}
		}
		return nil
	})
	return result, err
}

func clientSessionOptions(dir, model string, events copilot.SessionEventHandler) *copilot.CreateSessionOptions {
	off, on := false, true
	return &copilot.CreateSessionOptions{
		Model: model, WorkingDirectory: dir, ConfigDirectory: dir, EnableConfigDiscovery: &off,
		Permissions: copilot.SessionPermissionOptions{
			OnRequest: func(copilot.PermissionRequest, copilot.PermissionInvocation) (rpc.PermissionDecision, error) {
				return &rpc.PermissionDecisionReject{}, nil
			},
		},
		Git:        copilot.SessionGitOptions{EnableHostGitOperations: &off, CoauthorEnabled: &off},
		Tools:      copilot.SessionToolOptions{AvailableTools: []string{}, ManageScheduleEnabled: &off},
		Agents:     copilot.SessionAgentOptions{IncludedBuiltinAgents: []string{}},
		Skills:     copilot.SessionSkillOptions{Enabled: &off},
		Extensions: copilot.SessionExtensionOptions{Enabled: &off},
		GitHub: copilot.SessionGitHubOptions{
			FetchManagedSettings: &off,
			TelemetryEnabled:     &off,
			InteractiveUser:      &off,
		},
		State:  copilot.SessionStateOptions{EnableCrossSessionStore: &off},
		Events: copilot.SessionEventOptions{Streaming: &on, OnEvent: events},
	}
}
func (c connection) copilotReply(ctx context.Context, model, prompt string, emit func(string) error) error {
	return c.copilot(ctx, func(client *copilot.Client, dir string) error {
		var mu sync.Mutex
		var fail error
		sent := false
		session, e := client.CreateSession(ctx, clientSessionOptions(dir, model, func(event copilot.SessionEvent) {
			if msg, ok := event.Data.(*copilot.AssistantMessageDeltaData); ok && msg.DeltaContent != "" {
				mu.Lock()
				defer mu.Unlock()
				if fail == nil {
					fail = emit(msg.DeltaContent)
					sent = true
				}
			}
		}))
		if e != nil {
			return errors.New("Copilot 会话未能启动，请确认账户和模型可用")
		}
		defer session.Disconnect()
		maxTurns := uint32(0)
		final, e := session.SendAndWait(ctx, copilot.MessageOptions{Prompt: prompt, MaxToolTurns: &maxTurns})
		mu.Lock()
		defer mu.Unlock()
		if fail != nil {
			return fail
		}
		if e != nil || final == nil {
			return errors.New("Copilot 请求未完成，请检查模型权限和额度")
		}
		if !sent {
			if msg, ok := final.Data.(*copilot.AssistantMessageData); ok && msg.Content != "" {
				return emit(msg.Content)
			}
			return badReply
		}
		return nil
	})
}
