package native

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Mod is Command on macOS and Control on other systems. Stored overrides are
// scoped to the account, client type and keyboard platform. No command text
// supplied by a client can become an executable action.
type commandBinding struct {
	ID       string   `json:"id"`
	Group    string   `json:"group"`
	Label    string   `json:"label"`
	Keys     []string `json:"keys"`
	Defaults []string `json:"defaults"`
}

func defaultCommands(web bool) []commandBinding {
	result := []commandBinding{}
	add := func(group, id, label string, keys ...string) {
		if keys == nil {
			keys = []string{}
		}
		result = append(result, commandBinding{id, group, label, keys, keys})
	}
	native := func(key, browser string) string {
		if web {
			return browser
		}
		return key
	}
	add("对话", "newChat", "新建对话", native("Mod+N", "Mod+Alt+Shift+N"))
	add("对话", "newTemporaryChat", "新建临时对话", native("Mod+Shift+N", "Mod+Alt+N"))
	add("对话", "newStandaloneChat", "新建未分组对话")
	add("对话", "searchChats", "搜索对话记录", native("Mod+Shift+H", "Mod+Alt+H"))
	add("对话", "openModelPicker", "选择模型", native("Mod+Shift+M", "Mod+Alt+M"))
	add("对话", "openProjectPicker", "选择对话项目", native("Mod+Shift+P", "Mod+Alt+P"))
	add("对话", "openMcpServers", "为当前对话设置连接器")
	add("对话", "openChatFiles", "打开对话资料")
	add("对话", "attachFiles", "添加附件", "Mod+Alt+U")
	add("对话", "openComposerMenu", "打开附件和工具菜单")
	add("对话", "sendMessage", "发送输入内容", "Enter")
	add("对话", "queueMessage", "将草稿加入待发队列")
	add("对话", "steerMessage", "打断回复并优先发送草稿")
	add("对话", "stopGeneration", "停止生成", "Escape")
	add("对话", "approveToolRequest", "允许一次当前工具请求")
	add("对话", "declineToolRequest", "拒绝当前工具请求")
	add("对话", "cycleReasoningEffort", "循环调整推理强度")
	add("对话", "increaseReasoningEffort", "提高推理强度")
	add("对话", "decreaseReasoningEffort", "降低推理强度")
	add("对话", "renameChat", "重命名当前对话")
	add("对话", "forkChat", "从最后一条消息新建分支")
	add("对话", "copyChatAsMarkdown", "复制对话为 Markdown")
	add("对话", "copySessionId", "复制会话标识")
	add("对话", "archiveChat", "归档或恢复所选对话")
	add("对话", "markChatUnread", "标记对话未读")
	add("对话", "togglePinChat", "置顶或取消置顶对话")
	add("对话", "selectAllChats", "选择所有可见对话")
	add("对话", "clearChatSelection", "清空对话选择")
	add("对话", "deleteSelectedChats", "删除所选对话")
	add("对话", "clearAllUnreads", "全部标记为已读")
	add("语音", "startDictation", "开始或停止语音输入")
	add("语音", "readLastReplyAloud", "朗读或停止朗读最近回复")
	add("语音", "toggleAutoReadAloud", "切换回复自动朗读")
	add("导航", "previousRecentlyViewedChat", "返回上次查看的对话")
	add("导航", "nextRecentlyViewedChat", "前进到下次查看的对话")
	add("导航", "previousChat", "上一条对话", "Mod+Alt+ArrowUp")
	add("导航", "nextChat", "下一条对话", "Mod+Alt+ArrowDown")
	add("导航", "nextChatNeedingAttention", "下一条需要处理的对话")
	for i := 1; i <= 6; i++ {
		n := strconv.Itoa(i)
		add("导航", "goToRecentChat"+n, "打开最近对话 "+n, "Mod+Alt+"+n)
	}
	add("导航", "switchToChat", "前往对话")
	add("导航", "switchToProjects", "前往项目")
	add("导航", "switchToHub", "前往模型库")
	add("导航", "switchToTrain", "前往训练")
	add("导航", "switchToRuns", "前往训练记录")
	add("导航", "switchToLibrary", "前往资源库")
	add("导航", "switchToMonitor", "前往系统监控")
	if !web {
		for i := 0; i < 5; i++ {
			index := len(result) - 5 + i
			result[index].Keys = []string{"Mod+" + strconv.Itoa(i+1)}
			result[index].Defaults = result[index].Keys
		}
	}
	add("导航", "switchToRecipes", "前往数据配方")
	add("导航", "switchToImages", "前往图像工作区")
	add("导航", "switchToVideo", "前往视频工作区")
	add("导航", "switchToAudio", "前往音频工作区")
	add("导航", "switchToExport", "前往导出")
	add("导航", "toggleSidebar", "展开或折叠导航栏", "Mod+B")
	add("导航", "toggleApiMonitor", "切换 API 活动监控")
	add("浏览器", "newBrowserTab", "新建内置浏览器标签页", native("Mod+T", "Mod+Alt+T"))
	add("浏览器", "reopenBrowserTab", "恢复上次关闭的内置标签页", native("Mod+Shift+T", "Mod+Alt+Shift+T"))
	add("浏览器", "toggleBrowserFullView", "切换内置浏览器全屏")
	add("对话侧栏", "toggleSidePanel", "展开或关闭对话侧栏", native("Mod+Shift+B", "Mod+Alt+B"))
	add("对话侧栏", "openSidePanelPlan", "打开待办")
	add("对话侧栏", "openSidePanelActivity", "打开工具步骤")
	add("对话侧栏", "openSidePanelFiles", "打开对话文件")
	add("对话侧栏", "openSidePanelChanges", "打开文件变更")
	add("对话侧栏", "openSidePanelSideChat", "开始或继续旁聊")
	add("对话侧栏", "openSidePanelResearch", "打开研究")
	add("对话侧栏", "openSidePanelSettings", "打开运行设置")
	add("对话侧栏", "toggleEditorPreview", "显示或隐藏编辑器预览")
	add("其他", "findInPage", "查找页面或对话内容", "Mod+F")
	add("其他", "openSettings", "打开设置", native("Mod+,", "Mod+Alt+,"))
	add("其他", "openKeyboardShortcuts", "查看快捷键", "Mod+/")
	add("其他", "openCommandPalette", "打开命令面板", "Mod+K")
	add("其他", "logOut", "退出网页登录")
	return result
}

var shortcutKey = regexp.MustCompile(
	`^(?:[A-Z0-9]|[-=,./;'\[\]\\]|Enter|Escape|Tab|Space|Arrow(?:Left|Right|Up|Down)|Backspace|Home|End|PageUp|PageDown|Delete|F(?:[1-9]|1[0-9]|2[0-4]))$`,
)
var shortcutModifiers = []string{"Mod", "Ctrl", "Alt", "Shift"}

func checkShortcut(action, combo string, web, mac bool) error {
	if len(combo) > 64 {
		return errors.New("按键组合过长")
	}
	parts := strings.Split(combo, "+")
	point := -1
	for _, key := range parts[:len(parts)-1] {
		index := slices.Index(shortcutModifiers, key)
		if index <= point || key == "Ctrl" && !mac {
			return errors.New("不支持的修饰键")
		}
		point = index
	}
	key := parts[len(parts)-1]
	if !shortcutKey.MatchString(key) {
		return errors.New("无法识别按键")
	}
	if combo == "Enter" && action == "sendMessage" || combo == "Escape" && action == "stopGeneration" {
		return nil
	}
	if len(parts) == 1 || len(parts) == 2 && parts[0] == "Shift" {
		return errors.New("请同时使用 Ctrl、Command 或 Alt 修饰键")
	}
	if action == "approveToolRequest" && (len(parts) < 3 || key == "Enter" || key == "Space") {
		return errors.New("批准工具时请使用两个修饰键和一个非回车、非空格的按键")
	}
	if slices.Contains(
		[]string{
			"Mod+W",
			"Mod+Q",
			"Mod+X",
			"Mod+C",
			"Mod+V",
			"Mod+Z",
			"Mod+Shift+V",
			"Mod+Shift+Z",
			"Alt+F4",
			"Mod+Tab",
			"Alt+Tab",
			"Mod+Alt+Delete",
			"Mod+Space",
			"Mod+H",
			"Mod+M",
		},
		combo,
	) {
		return errors.New("该组合保留给系统和文本编辑")
	}
	if combo == "Mod+A" && action != "selectAllChats" {
		return errors.New("全选键只能用于选择对话")
	}
	if combo == "Mod+Enter" && action != "sendMessage" || combo == "Mod+Shift+Enter" {
		return errors.New("该组合用于发送或排队")
	}
	if web &&
		(slices.Contains([]string{"Mod+N", "Mod+T", "Mod+R", "Mod+L", "Mod+,", "Mod+Shift+T", "Mod+Shift+N", "Mod+Shift+W", "Mod+Shift+B", "Mod+Shift+O", "Mod+Shift+H", "Mod+Shift+P", "Mod+Shift+M", "Mod+Shift+R", "Mod+Shift+I", "Mod+Shift+J", "Mod+Shift+C", "Mod+Shift+Delete"}, combo) || len(parts) == 2 && parts[0] == "Mod" && key >= "1" && key <= "9") {
		return errors.New("浏览器保留此快捷键，请换用其他组合")
	}
	return nil
}
func resolveCommands(options M, web, mac bool) ([]commandBinding, error) {
	commands := defaultCommands(web)
	seen := map[string]string{}
	for n, cmd := range commands {
		if raw, ok := options[cmd.ID]; ok {
			values := list(raw)
			if values == nil || len(values) > 4 {
				return nil, errors.New("每项最多可设四组快捷键")
			}
			commands[n].Keys = []string{}
			for _, v := range values {
				key, ok := v.(string)
				if !ok {
					return nil, errors.New("无效的按键")
				}
				if e := checkShortcut(cmd.ID, key, web, mac); e != nil {
					return nil, e
				}
				commands[n].Keys = append(commands[n].Keys, key)
			}
		}
		for _, combo := range commands[n].Keys {
			if label := seen[combo]; label != "" {
				return nil, fmt.Errorf("快捷键冲突，已用于「%s」和「%s」", label, cmd.Label)
			}
			seen[combo] = cmd.Label
		}
	}
	return commands, nil
}
func (s *Service) shortcutHTTP(r *http.Request, m M) (any, error) {
	if !s.owner() {
		return nil, noAccess
	}
	client := r.URL.Query().Get("client")
	if !slices.Contains([]string{"desktop", "desktop-mac", "web", "web-mac"}, client) {
		return nil, errors.New("未知快捷键平台")
	}
	web, mac := strings.HasPrefix(client, "web"), strings.HasSuffix(client, "-mac")
	key := "bq_shortcuts:" + client
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	v := obj(s.get(key, nil))
	options := obj(v["options"])
	if r.Method == "PUT" {
		if m["revision"] != str(v, "revision") {
			return nil, errors.New("快捷键已更改，请先刷新")
		}
		id := str(m, "action")
		if m["reset_all"] == true {
			options = M{}
		} else {
			if !slices.ContainsFunc(defaultCommands(web), func(c commandBinding) bool { return c.ID == id }) {
				return nil, errors.New("未知快捷键动作")
			}
			if m["reset"] == true {
				delete(options, id)
			} else {
				options[id] = m["keys"]
			}
		}
	} else if r.Method != "GET" {
		return nil, pass
	}
	commands, e := resolveCommands(options, web, mac)
	if e != nil {
		return nil, e
	}
	if r.Method == "PUT" {
		v = M{"revision": randomID(), "options": options}
		if e = s.set(key, v); e != nil {
			return nil, e
		}
	}
	return M{"revision": str(v, "revision"), "commands": commands}, nil
}
