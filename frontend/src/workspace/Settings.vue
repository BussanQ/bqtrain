<script setup lang="ts">
import { computed, ref } from 'vue'
import {
  ArrowUpRight,
  Box,
  Boxes,
  Brain,
  Database,
  FolderCog,
  KeyRound,
  Layers,
  Network,
  Palette,
  ScrollText,
  ServerCog,
  Users,
} from 'lucide-vue-next'
import { studioConnected, alertError, engine, navigate, openStudio, route, saveText } from '../api'
import ServicePrompt from './ServicePrompt.vue'
import Sheet from './Sheet.vue'
import { prefs } from '../preferences'
import { pages } from '../navigation'
import './common.css'
import Providers from './Providers.vue'
import HubSettings from './HubSettings.vue'
import APIKeys from './APIKeys.vue'
import InferenceSettings from './InferenceSettings.vue'
import EmbeddingSettings from './EmbeddingSettings.vue'
import NetworkSettings from './NetworkSettings.vue'
import AccountSettings from './AccountSettings.vue'
import MemorySettings from './MemorySettings.vue'
import Diagnostics from './Diagnostics.vue'
import CacheSettings from './CacheSettings.vue'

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
  { id: 'providers', name: '模型提供商', icon: Boxes, view: Providers },
  { id: 'hub', name: '模型源与路径', icon: FolderCog, view: HubSettings },
  { id: 'inference', name: '推理与资源', icon: Layers, view: InferenceSettings },
  { id: 'embedding', name: '嵌入与语音', icon: Box, view: EmbeddingSettings },
  { id: 'memory', name: '对话与记忆', icon: Brain, view: MemorySettings },
  { id: 'keys', name: 'API 密钥', icon: KeyRound, view: APIKeys },
  { id: 'network', name: '网络与工具', icon: Network, view: NetworkSettings },
  { id: 'accounts', name: '账户与权限', icon: Users, view: AccountSettings },
  { id: 'cache', name: '存储空间', icon: Database, view: CacheSettings },
  { id: 'diagnostics', name: '诊断与日志', icon: ScrollText, view: Diagnostics },
]
const selected = computed(() => sections.find((s) => s.id === route.params.tab) || sections[0])
const colors = { teal: '松石绿', ocean: '海蓝', indigo: '靛紫', clay: '陶红' }
const themes = { system: '跟随系统', light: '浅色', dark: '深色' }
const mac = computed(() => engine.value?.platform === 'darwin')
</script>
<template>
  <div class="page space settings">
    <div class="page-head">
      <h1>设置</h1>
      <button class="secondary" @click="openStudio('/settings')">
        Studio 设置
        <ArrowUpRight :size="15" />
      </button>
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
          {{ s.name }}
        </button>
        <hr />
        <button @click="navigate('runtime')">
          <ServerCog :size="16" />
          运行环境
          <ArrowUpRight :size="13" />
        </button>
      </nav>
      <div class="section">
        <ServicePrompt v-if="!studioConnected() && selected.view && (engine?.ownerLocked || !['hub', 'inference', 'providers'].includes(selected.id))" :title="selected.name" />
        <component :is="selected.view" v-else-if="selected.view" :key="selected.id" />
        <div v-else class="stack">
          <section class="panel stack">
            <h2>外观</h2>
            <div class="themes">
              <button v-for="(label, k) in themes" :class="{ active: prefs.theme === k }" @click="prefs.theme = k">
                <div class="preview" :class="k">
                  <i />
                  <i />
                  <i />
                </div>
                {{ label }}
              </button>
            </div>
            <div class="between">
              <h3>强调色</h3>
              <div class="row">
                <button
                  class="swatch"
                  v-for="(name, k) of colors"
                  :class="[k, { active: prefs.accent === k }]"
                  :title="name"
                  :aria-label="name"
                  @click="prefs.accent = k"
                />
              </div>
            </div>
            <div class="between">
              <div class="fill">
                <h3>紧凑导航</h3>
                <p class="hint">缩小侧边栏行距，显示更多页面入口。</p>
              </div>
              <input aria-label="紧凑导航" type="checkbox" v-model="prefs.compact" />
            </div>
            <div class="between">
              <div>
                <h3>顶部资源监控</h3>
                <p class="hint">定期刷新内存、处理器与训练进度。</p>
              </div>
              <input aria-label="顶部资源监控" type="checkbox" v-model="prefs.requestStats" />
            </div>
            <div v-if="mac" class="between">
              <div>
                <h3>显示菜单栏图标</h3>
                <p class="hint">从菜单栏查看训练进度。关闭主窗口会保留后台服务，按 ⌘Q 可退出应用。</p>
              </div>
              <input aria-label="显示菜单栏图标" type="checkbox" v-model="prefs.menuBar" />
            </div>
            <div class="between">
              <h3>启动时打开</h3>
              <select v-model="prefs.landing" aria-label="启动页">
                <option v-for="page of pages" :value="page.id" :key="page.id">{{ page.title }}</option>
              </select>
            </div>
          </section>
          <section class="panel">
            <h2>快捷键</h2>
            <div class="list">
              <div
                class="between"
                v-for="(k, name) of { 搜索页面和对话: 'K', 收起或展开导航栏: 'B', 新建对话: 'N', 打开设置: ',' }"
              >
                <span>{{ name }}</span>
                <span>
                  <kbd>{{ mac ? '⌘' : 'Ctrl' }}</kbd>
                  <kbd>{{ k }}</kbd>
                </span>
              </div>
            </div>
          </section>
          <section class="panel stack">
            <div class="between">
              <h2>BQTrain</h2>
              <span class="badge">0.4.0</span>
            </div>
            <p class="hint">
              桌面端使用 Go、Wails 和 Vue。本机 Go 网关负责 GGUF、MLX、本机兼容 API、外部模型对话、MCP、搜索、文档检索、下载、监控和定时任务。训练等功能需要单独启动 Studio。
            </p>
            <div class="tools">
              <button @click="navigate('runtime')" class="secondary">管理运行环境</button>
              <button @click="navigate('studio')">打开工作台</button>
              <button @click="showNotices">第三方声明</button>
            </div>
          </section>
        </div>
      </div>
    </div>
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
