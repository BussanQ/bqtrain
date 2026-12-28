<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  ArrowUpRight,
  Archive,
  Info,
  FlaskConical,
  Box,
  Boxes,
  Brain,
  Database,
  FolderCog,
  KeyRound,
  Keyboard,
  MessagesSquare,
  Mic,
  Layers,
  Network,
  Palette,
  ScrollText,
  ServerCog,
  Users,
} from 'lucide-vue-next'
import { alertError, navigate, route, saveText } from '../api'
import Sheet from './Sheet.vue'
import { prefs } from '../preferences'
import { pages } from '../navigation'
import './common.css'
import Providers from './Providers.vue'
import HubSettings from './HubSettings.vue'
import APIKeys from './APIKeys.vue'
import AgentSettings from './AgentSettings.vue'
import InferenceSettings from './InferenceSettings.vue'
import SystemOne from './SystemOne.vue'
import EmbeddingSettings from './EmbeddingSettings.vue'
import VoiceSettings from './VoiceSettings.vue'
import NetworkSettings from './NetworkSettings.vue'
import ComputerSettings from './ComputerSettings.vue'
import SandboxSettings from './SandboxSettings.vue'
import PersonSettings from './PersonSettings.vue'
import AccountSettings from './AccountSettings.vue'
import { appearance, quickStyle } from '../appearance'
import AppearanceSettings from './AppearanceSettings.vue'
import LanguageSelect from './LanguageSelect.vue'
import { label as tr } from '../language'
import ShortcutSettings from './ShortcutSettings.vue'
import ProfileSettings from './ProfileSettings.vue'
import ImportSettings from './ImportSettings.vue'
import ChatPreferences from './ChatPreferences.vue'
import DisplayOptions from './DisplayOptions.vue'
import DesktopStartup from './DesktopStartup.vue'
import ComputeStartup from './ComputeStartup.vue'
import UpdateSettings from './UpdateSettings.vue'
import ResetPreferences from './ResetPreferences.vue'
import MemorySettings from './MemorySettings.vue'
import FirstRun from './FirstRun.vue'
import About from './About.vue'
import Developer from './Developer.vue'
import Diagnostics from './Diagnostics.vue'
import CacheSettings from './CacheSettings.vue'

import { browserMode, user, restricted, remote } from '../web'
const setup = ref(false)
watch(
  () => route.key,
  () => {
    setup.value = route.page === 'settings' && route.params.setup === '1'
  },
  { immediate: true }
)
const notices = ref('')
async function showNotices() {
  try {
    const file = await fetch('/third-party.txt')
    if (!file.ok) throw new Error('无法打开随附的第三方声明')
    notices.value = await file.text()
  } catch (error) {
    alertError(error)
  }
}
const sections = [
  { id: 'general', name: '桌面偏好', icon: Palette, view: null },
  { id: 'profile', name: '个人资料', icon: Users, view: ProfileSettings },
  { id: 'appearance', name: '外观与布局', icon: Palette, view: AppearanceSettings },
  { id: 'chat', name: '对话偏好', icon: MessagesSquare, view: ChatPreferences },
  { id: 'shortcuts', name: '键盘快捷键', icon: Keyboard, view: ShortcutSettings },
  { id: 'providers', name: '模型提供商', icon: Boxes, view: Providers },
  { id: 'hub', name: '模型源与路径', icon: FolderCog, view: HubSettings },
  { id: 'inference', name: '推理与资源', icon: Layers, view: InferenceSettings },
  { id: 'systemone', name: '结构化决策', icon: Brain, view: SystemOne },
  { id: 'embedding', name: '嵌入模型', icon: Box, view: EmbeddingSettings },
  { id: 'voice', name: '语音与听写', icon: Mic, view: VoiceSettings },
  { id: 'characters', name: '角色与助手', icon: Users, view: PersonSettings },
  { id: 'memory', name: '对话与记忆', icon: Brain, view: MemorySettings },
  { id: 'transfer', name: '导入与导出', icon: Archive, view: ImportSettings },
  { id: 'keys', name: 'API 密钥', icon: KeyRound, view: APIKeys },
  ...(!remote.value ? [{ id: 'agents', name: '编程助手', icon: ServerCog, view: AgentSettings }] : []),
  { id: 'sandbox', name: '代码沙盒', icon: Box, view: SandboxSettings },
  ...(!browserMode ? [{ id: 'computer', name: '电脑操作', icon: ServerCog, view: ComputerSettings }] : []),
  { id: 'network', name: '网络与工具', icon: Network, view: NetworkSettings },
  { id: 'accounts', name: '账户与权限', icon: Users, view: AccountSettings },
  { id: 'cache', name: '存储空间', icon: Database, view: CacheSettings },
  { id: 'diagnostics', name: '诊断与日志', icon: ScrollText, view: Diagnostics },
  ...(!remote.value ? [{ id: 'developer', name: '开发者模式', icon: FlaskConical, view: Developer }] : []),
  { id: 'about', name: '关于与帮助', icon: Info, view: About },
]
if (user.value && (!user.value.owner || restricted.value))
  sections.splice(
    0,
    sections.length,
    ...sections.filter(
      (s) =>
        [
          'general',
          'profile',
          'appearance',
          'chat',
          'shortcuts',
          'providers',
          'memory',
          'transfer',
          'accounts',
          'characters',
          'about',
        ].includes(s.id) ||
        (!restricted.value && ['keys', 'voice'].includes(s.id))
    )
  )
const selected = computed(() => sections.find((s) => s.id === route.params.tab) || sections[0])
const colors = { teal: '松石绿', ocean: '海蓝', indigo: '靛紫', clay: '陶红' }
const themes = { system: '跟随系统', light: '浅色', dark: '深色' }
</script>
<template>
  <div class="page space settings">
    <div class="page-head">
      <h1>设置</h1>
    </div>
    <div class="settings-grid">
      <nav class="options">
        <button
          v-for="s in sections"
          :key="s.id"
          :class="{ chosen: selected.id === s.id }"
          @click="navigate('settings', { tab: s.id })"
        >
          <component :is="s.icon" :size="16" />
          {{ tr(s.name) }}
        </button>
        <hr />
        <button v-if="!browserMode" @click="navigate('runtime')">
          <ServerCog :size="16" />
          运行环境
          <ArrowUpRight :size="13" />
        </button>
      </nav>
      <div class="section">
        <component :is="selected.view" v-if="selected.view" :key="selected.id" />
        <div v-else class="stack">
          <section class="panel stack">
            <h2>外观</h2>
            <LanguageSelect />
            <div class="themes">
              <button
                v-for="(label, k) in themes"
                :class="{ active: appearance.theme === k }"
                @click="quickStyle({ theme: k }).catch(alertError)"
              >
                <div class="preview" :class="k">
                  <i />
                  <i />
                  <i />
                </div>
                {{ tr(label) }}
              </button>
            </div>
            <div class="between">
              <h3>强调色</h3>
              <div class="row">
                <button
                  class="swatch"
                  v-for="(name, k) of colors"
                  :class="[k, { active: appearance.accent === k }]"
                  :title="tr(name)"
                  :aria-label="tr(name)"
                  @click="quickStyle({ accent: k, light_accent: '', dark_accent: '' }).catch(alertError)"
                />
              </div>
            </div>
            <div class="between">
              <div class="fill">
                <h3>紧凑导航</h3>
                <p class="hint">缩小侧边栏行距，显示更多页面入口。</p>
              </div>
              <input
                aria-label="紧凑导航"
                type="checkbox"
                :checked="appearance.compact"
                @change="quickStyle({ compact: !appearance.compact }).catch(alertError)"
              />
            </div>
            <div class="between">
              <div>
                <h3>顶部资源监控</h3>
                <p class="hint">定期刷新内存、处理器与训练进度。</p>
              </div>
              <input aria-label="顶部资源监控" type="checkbox" v-model="prefs.requestStats" />
            </div>
            <div class="between">
              <h3>启动时打开</h3>
              <select v-model="prefs.landing" aria-label="启动页">
                <option v-for="page of pages" :value="page.id" :key="page.id">{{ tr(page.title) }}</option>
              </select>
            </div>
          </section>
          <DisplayOptions />
          <DesktopStartup v-if="!browserMode || (user?.owner && !restricted && !remote)" />
          <ComputeStartup v-if="!browserMode || (user?.owner && !restricted && !remote)" />
          <UpdateSettings v-if="!browserMode || (user?.owner && !restricted && !remote)" />
          <section class="panel between">
            <h2>快捷键</h2>
            <button class="secondary" @click="navigate('settings', { tab: 'shortcuts' })">查看或修改组合键</button>
          </section>
          <section class="panel stack">
            <div class="between">
              <h2>BQTrain</h2>
              <button @click="navigate('settings', { tab: 'about' })">关于与帮助</button>
            </div>
            <p class="hint">
              桌面端使用 Go、Wails 和 Vue。本机 Go 网关负责 GGUF、MLX、本机兼容
              API、外部模型对话、MCP、搜索、文档检索、下载、监控和定时任务。训练和导出由 Go 调度独立计算进程。
            </p>
            <div class="tools">
              <button
                v-if="!browserMode || (user?.owner && !restricted && !remote)"
                @click="navigate('runtime')"
                class="secondary"
              >
                管理运行环境
              </button>
              <button class="secondary" @click="setup = true">首次设置</button>
              <button @click="navigate('chat', { tour: '1' })">工作台导览</button>
              <button @click="showNotices">第三方声明</button>
            </div>
          </section>
          <ResetPreferences />
        </div>
      </div>
    </div>
    <FirstRun v-if="setup" @close="setup = false" />
    <Sheet v-if="notices" title="第三方组件与许可声明" :width="800" @close="notices = ''">
      <pre class="notices">{{ notices }}</pre>
      <template #footer>
        <button class="secondary" @click="saveText('BQTrain-ThirdParty.txt', notices).catch(alertError)">
          另存为文本
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.notices {
  user-select: text;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font-size: 12px;
  line-height: 1.6;
  margin: 0;
}
.settings {
  max-width: 1200px;
}
.settings-grid {
  display: grid;
  grid-template-columns: 168px minmax(0, 1fr);
  align-items: start;
  gap: 24px;
}
.options {
  display: grid;
  gap: 4px;
  position: sticky;
  top: 16px;
  max-height: calc(100vh - 100px);
  overflow: auto;
}
.options button {
  gap: 10px;
  justify-content: flex-start;
  color: var(--muted);
  padding: 9px 13px;
}
.options button:hover:not(:disabled, .chosen) {
  color: var(--text);
}
.options button.chosen {
  background: var(--tint);
  color: var(--accent);
  font-weight: 550;
}
.section,
.section :deep(.stack) {
  min-width: 0;
  grid-template-columns: minmax(0, 1fr);
}
.section :deep(.stack.panel > h2) {
  margin-bottom: 0;
}
.section :deep(.row-title) {
  font-weight: 550;
  font-size: 14px;
}
.section :deep(.between > select),
.section :deep(.between > input[type='number']) {
  max-width: 190px;
  width: auto;
}
.section :deep(.switches label) {
  padding: 2px 0;
}
.section .panel.stack > .between + .between {
  border-top: 1px solid var(--border);
  padding-top: 16px;
}
.themes {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
}
.themes button {
  display: grid;
  gap: 8px;
  padding: 7px 7px 10px;
  font-size: 13px;
  border: 1px solid var(--border);
  border-radius: 12px;
  grid-template-columns: 1fr;
}
.themes button:hover:not(:disabled, .active) {
  border-color: var(--border-strong);
}
.themes .active {
  border-color: var(--accent);
  background: var(--tint);
  color: var(--accent);
}
.preview {
  display: grid;
  gap: 6px;
  border-radius: 7px;
  background: #f1f3f2;
  height: 80px;
  align-content: center;
  border: 1px solid #87928f22;
  justify-items: start;
  padding: 0 17%;
  box-shadow: inset 13px 0 #98a09e26;
}
.preview i {
  display: block;
  width: 48%;
  height: 7px;
  border-radius: 7px;
  background: #8a999449;
}
.preview i:nth-child(2) {
  width: 90%;
}
.preview i:last-child {
  width: 32%;
  background: var(--accent);
}
.dark {
  background: #1a1f1d;
}
.system {
  background: linear-gradient(120deg, #fafbf9 50%, #1a1f1d 50%);
}
.swatch {
  width: 22px;
  height: 22px;
  padding: 0;
  margin: 0 3px;
  border-radius: 50%;
  background: var(--shade);
}
.swatch.active,
.swatch:hover:not(:disabled) {
  outline: 2px solid var(--shade);
  outline-offset: 2px;
  background: var(--shade);
}
.teal {
  --shade: #116951;
}
.ocean {
  --shade: #176bb4;
}
.indigo {
  --shade: #7353bf;
}
.clay {
  --shade: #b25437;
}
@container (max-width:970px) {
  .settings-grid {
    grid-template-columns: 143px minmax(0, 1fr);
    gap: 15px;
  }
  .options button {
    font-size: 13px;
    padding-inline: 9px;
  }
  .section :deep(.panel) {
    padding: 16px;
  }
  .section :deep(.grid3) {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
@container (max-width:740px) {
  .settings-grid {
    grid-template-columns: minmax(0, 1fr);
  }
  .options {
    display: flex;
    overflow: auto;
    position: static;
    padding-bottom: 5px;
  }
  .options hr {
    display: none;
  }
}
</style>
