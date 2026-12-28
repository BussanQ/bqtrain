package main

import (
	"os"
	"path/filepath"
	"testing"

	"bqtrain/internal/hostenv"
)

func TestHistoryTransferBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	home := t.TempDir()
	for _, key := range []string{"HOME", "USERPROFILE", "CODEX_HOME", "CLAUDE_CONFIG_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "GEMINI_CLI_HOME", "DSH_HOME", "HERMES_HOME", "JAN_DATA_FOLDER", "PI_CODING_AGENT_DIR", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, home)
	}
	for name, data := range map[string]string{
		"config.toml": "[mcp_servers.localfixture]\nurl='https://example.invalid/fixture'\n",
		"AGENTS.md":   "Fixture instructions",
		"sessions/rollout-first.jsonl": `{"type":"session_meta","payload":{"id":"first","cwd":"/tmp/example"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"测试项目聊天"}}
{"type":"response_item","payload":{"type":"message","role":"assistant","content":"测试回复"}}
`,
		"sessions/rollout-second.jsonl": `{"type":"session_meta","payload":{"id":"second"}}
{"type":"response_item","payload":{"type":"message","role":"user","content":"单独的对话"}}
`,
		"batch/csv.csv":       "prompt,completion\nCSV file,example\n",
		"batch/fixture.md":    "# Markdown file\n## 用户\n提问\n## 助手\n回答\n",
		"batch/bad.json":      "broken",
		"batch/partial.jsonl": "{\"messages\":[{\"role\":\"user\",\"content\":\"识别部分记录\"}]}\nmalformed",
	} {
		path := filepath.Join(home, name)
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("BQ_TEST_IMPORT_FOLDER", filepath.Join(home, "batch"))
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{Tools: true}), "transfer")
}

func TestShortcutBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{}), "keys")
}

func TestLocaleBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{}), "locale")
}

func TestAppearanceBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{}), "appearance")
}
func TestPickerBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{}), "picker")
}
func TestFirstSetupBrowser(t *testing.T) {
	if os.Getenv("BQ_NATIVE_PLAYWRIGHT") == "" {
		t.Skip("requires isolated Chromium")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("HF_HUB_CACHE", t.TempDir())
	browserFixture(t, localApp(t, t.TempDir(), hostenv.Config{}), "setup")
}
