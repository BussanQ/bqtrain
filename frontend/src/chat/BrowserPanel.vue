<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  ArrowLeft,
  ArrowRight,
  Bookmark,
  Clock,
  Code2,
  Copy,
  Download,
  ExternalLink,
  Globe,
  Maximize2,
  Minimize2,
  PanelRightClose,
  Play,
  Plus,
  RefreshCw,
  Settings,
  Shield,
  Trash2,
  X,
} from 'lucide-vue-next'
import { alertError, api, confirmAction, copy, external, notify, saveText } from '../api'
import { date, bytes } from '../workspace/common'
import {
  act,
  browserEnabled,
  allowSite,
  bookmark,
  changeView,
  closePanel,
  closeTab,
  data,
  navigateBrowser,
  panel as v,
  reloadFrame,
  runPreview,
  selectTab,
  settings,
} from './browser'
const image = ref<HTMLImageElement>(),
  query = ref(''),
  input = ref(''),
  folder = ref('')
const expandedLogs = ref(false)
const log = computed(() => (v.preview && !v.section ? v.frame?.console : undefined))
const links = computed(() =>
  v.prefs.entries.filter(
    (l) =>
      l.kind === (v.section === 'bookmarks' ? 'bookmark' : 'history') &&
      (l.title + ' ' + l.url + ' ' + l.folder).toLowerCase().includes(query.value.toLowerCase())
  )
)
const favorites = computed(() => v.prefs.entries.filter((l) => l.kind === 'bookmark'))
let timer = 0
onMounted(() => {
  timer = window.setInterval(reloadFrame, 750)
})
onBeforeUnmount(() => {
  clearInterval(timer)
  closePanel()
})
function point(e: MouseEvent) {
  const rect = image.value!.getBoundingClientRect()
  return {
    x: Math.max(0, ((e.clientX - rect.left) * v.frame!.width) / rect.width),
    y: Math.max(0, ((e.clientY - rect.top) * v.frame!.height) / rect.height),
  }
}
function click(e: MouseEvent) {
  if (!v.frame) return
  image.value?.focus()
  void act('click', point(e))
}
let lastWheel = 0
function wheel(e: WheelEvent) {
  if (!v.frame || performance.now() - lastWheel < 70) return
  lastWheel = performance.now()
  void act('scroll', {
    ...point(e),
    dx: Math.max(-4000, Math.min(4000, e.deltaX)),
    dy: Math.max(-4000, Math.min(4000, e.deltaY)),
  })
}
function key(e: KeyboardEvent) {
  if (!v.frame || e.metaKey || e.ctrlKey || e.altKey || e.isComposing) return
  if (e.key.length === 1) {
    e.preventDefault()
    void act('type', { text: e.key })
  } else if (
    [
      'Enter',
      'Escape',
      'Tab',
      'Backspace',
      'Delete',
      'ArrowUp',
      'ArrowDown',
      'ArrowLeft',
      'ArrowRight',
      'PageUp',
      'PageDown',
      'Home',
      'End',
    ].includes(e.key)
  ) {
    e.preventDefault()
    void act('key', { text: e.key })
  }
}
async function section(name: typeof v.section) {
  query.value = ''
  v.section = v.section === name ? '' : name
  if (!v.section || v.preview) return
  try {
    if (name === 'site') v.site = await api('/api/browser/tab', { id: v.id, action: 'site' })
    else await data()
  } catch (e) {
    alertError(e)
  }
}
async function clearSite() {
  if (
    !v.site ||
    !v.frame ||
    !(await confirmAction('清除 ' + v.site.origin + ' 的 Cookie 和站点数据？此操作可能退出登录。'))
  )
    return
  await act('clear-site', { url: v.frame.url })
  v.section = ''
  await act('reload')
}
async function clear(kind: string) {
  if (!(await confirmAction('确认清除选中的浏览器数据？'))) return
  try {
    if (kind === 'cookies') await act('clear-cookies')
    else await data({ action: 'clear', kind, confirm: true })
  } catch (e) {
    alertError(e)
  }
}
async function importLinks(e: Event) {
  const el = e.target as HTMLInputElement,
    file = el.files?.[0]
  el.value = ''
  if (!file) return
  if (file.size > 4 * 1024 * 1024) {
    notify('请选择不超过 4 MiB 的书签 HTML 文件。', 'error')
    return
  }
  try {
    await data({ action: 'import', folder: folder.value, html: await file.text() })
    notify('书签已导入')
  } catch (e) {
    alertError(e)
  }
}
async function insert() {
  if (!input.value) return
  const text = input.value
  input.value = ''
  await act('type', { text })
  image.value?.focus()
}
</script>
<template>
  <aside class="browser-panel" :class="{ full: v.full }" @keydown.stop>
    <header>
      <Globe v-if="!v.preview" :size="16" />
      <Code2 v-else :size="16" />
      <b>{{ v.preview ? (v.frame?.console?.external ? '作品预览 · 外部资源' : '作品预览 · 离线') : '浏览器' }}</b>
      <span class="grow" />
      <template v-if="!v.preview">
        <button title="网页书签" @click="section('bookmarks')"><Bookmark :size="15" /></button>
        <button title="浏览历史" @click="section('history')"><Clock :size="15" /></button>
        <button title="浏览器设置" @click="section('settings')"><Settings :size="15" /></button>
      </template>
      <template v-else>
        <button @click="section('source')">
          <Code2 :size="15" />
          代码
        </button>
        <button title="保存源文件" @click="saveText('preview.' + v.language, v.draft)">
          <Download :size="15" />
        </button>
        <button class="primary" :disabled="v.busy" @click="runPreview()">
          <Play :size="14" />
          运行预览
        </button>
      </template>
      <button :title="v.full ? '恢复侧栏' : '展开面板'" @click="changeView">
        <component :is="v.full ? Minimize2 : Maximize2" :size="16" />
      </button>
      <button title="关闭面板" @click="closePanel"><PanelRightClose :size="17" /></button>
    </header>
    <template v-if="!v.preview">
      <nav>
        <div class="tab" v-for="t in v.tabs" :key="t.id" :class="{ active: t.id === v.id }">
          <button :title="t.url" @click="selectTab(t.id)">{{ t.title || t.url || '新标签' }}</button>
          <button title="关闭标签页" @click="closeTab(t.id)"><X :size="12" /></button>
        </div>
        <button
          title="打开新标签页"
          @click="
            () => {
              v.section = ''
              act('open')
            }
          "
        >
          <Plus :size="15" />
        </button>
      </nav>
      <form class="address" @submit.prevent="navigateBrowser(v.address)">
        <button type="button" :disabled="!v.frame?.back" title="后退" @click="act('back')">
          <ArrowLeft :size="16" />
        </button>
        <button type="button" :disabled="!v.frame?.forward" title="前进" @click="act('forward')">
          <ArrowRight :size="16" />
        </button>
        <button type="button" title="刷新网页" :disabled="!v.id" @click="act('reload')">
          <RefreshCw :size="15" />
        </button>
        <button type="button" title="站点数据" :disabled="!v.frame?.url" @click="section('site')">
          <Shield :size="15" />
        </button>
        <input
          class="grow"
          autofocus
          type="text"
          v-model="v.address"
          list="browser-suggest"
          placeholder="输入网址或搜索"
          aria-label="网址或搜索"
        />
        <datalist id="browser-suggest">
          <option v-for="(l, i) in v.prefs.entries.slice(0, 70)" :value="l.url" :key="i">{{ l.title }}</option>
        </datalist>
        <button type="button" title="添加书签" :disabled="!v.frame?.url" @click="bookmark">
          <Bookmark :size="15" :fill="favorites.some((d) => d.url === v.frame?.url) ? 'currentColor' : 'none'" />
        </button>
        <button type="button" title="复制链接" :disabled="!v.frame?.url" @click="copy(v.frame?.url || '')">
          <Copy :size="15" />
        </button>
        <button
          type="button"
          title="外部浏览器打开"
          :disabled="!v.address"
          @click="external(v.address).catch(alertError)"
        >
          <ExternalLink :size="15" />
        </button>
      </form>
      <nav v-if="favorites.length && v.prefs.options.toolbar" class="favorites">
        <button
          v-for="mark in favorites"
          :key="mark.url"
          :title="mark.url"
          @click="navigateBrowser(mark.url, v.prefs.options.newTab)"
        >
          {{ mark.title }}
        </button>
      </nav>
    </template>
    <div v-if="v.problem" class="problem">
      {{ v.problem }}
      <button v-if="!v.preview && v.problem.includes('公网')" @click="allowSite">允许此地址 15 分钟</button>
    </div>
    <div v-if="v.section === 'source'" class="source">
      <p>运行前请检查代码。预览使用独立的 Chromium 进程，不共享工作台登录状态。</p>
      <label v-if="browserEnabled" class="row asset-permission">
        <input type="checkbox" v-model="v.resources" />
        本次运行允许加载外部脚本、样式、字体和媒体
      </label>
      <p v-if="v.frame?.console?.external" class="problem">
        上次运行仍有联网权限。
        <button type="button" @click="act('close')">停止预览</button>
      </p>
      <textarea spellcheck="false" aria-label="预览源代码" v-model="v.draft" />
    </div>
    <div v-else-if="v.section" class="body">
      <template v-if="v.section === 'site' && v.site">
        <h3>站点数据</h3>
        <p>{{ v.site.origin }} · {{ v.site.cookies }} 个 Cookie</p>
        <button class="secondary" @click="clearSite">清除此站点数据</button>
      </template>
      <template v-if="v.section === 'settings'">
        <h3>浏览器设置</h3>
        <label>
          对话中的网页链接
          <select v-model="v.prefs.options.links">
            <option value="external">系统默认浏览器</option>
            <option value="panel">内置浏览器</option>
          </select>
        </label>
        <label>
          搜索引擎
          <select v-model="v.prefs.options.search">
            <option value="bing">Bing</option>
            <option value="google">Google</option>
            <option value="duckduckgo">DuckDuckGo</option>
            <option value="baidu">百度</option>
          </select>
        </label>
        <label>
          <input type="checkbox" v-model="v.prefs.options.toolbar" />
          显示书签栏
        </label>
        <label>
          <input type="checkbox" v-model="v.prefs.options.newTab" />
          书签在新标签页打开
        </label>
        <label>
          <input type="checkbox" v-model="v.prefs.options.history" />
          记录访问历史
        </label>
        <label v-if="v.prefs.tools">
          <input type="checkbox" v-model="v.prefs.options.agent" />
          允许按次授权对话工具操作浏览器
        </label>
        <p>使用独立临时配置。关闭所有标签后清除会话 Cookie。书签和历史保存在当前工作区。</p>
        <button class="primary" @click="settings">保存设置</button>
        <button class="secondary" :disabled="!v.id" @click="clear('cookies')">清除所有 Cookie</button>
        <button class="secondary" @click="act('shutdown')">关闭所有标签</button>
      </template>
      <template v-if="v.section === 'bookmarks' || v.section === 'history'">
        <h3>{{ v.section === 'bookmarks' ? '网页书签' : '浏览历史' }}</h3>
        <input v-model.trim="query" type="search" placeholder="筛选名称或网址" />
        <div v-if="v.section === 'bookmarks'" class="import">
          <input placeholder="导入到文件夹（可选）" v-model.trim="folder" />
          <label>
            导入 HTML 书签
            <input type="file" accept=".html,.htm" @change="importLinks" />
          </label>
        </div>
        <button
          class="secondary"
          :disabled="!links.length"
          @click="clear(v.section === 'bookmarks' ? 'bookmark' : 'history')"
        >
          清空列表
        </button>
        <div class="entry" v-for="link in links" :key="link.url">
          <button class="grow" @click="navigateBrowser(link.url, v.prefs.options.newTab)">
            <b>{{ link.title || link.url }}</b>
            <small>{{ link.folder || date(link.visited) }} · {{ link.url }}</small>
          </button>
          <button
            title="移除"
            @click="data({ action: 'remove', kind: link.kind, url: link.url }).catch(alertError)"
          >
            <Trash2 :size="15" />
          </button>
        </div>
      </template>
      <button @click="v.section = ''">返回网页</button>
    </div>
    <template v-else>
      <div v-if="log && (log.blocked || log.errors)" class="preview-report">
        <span v-if="log.blocked">已拦截 {{ log.blocked }} 项</span>
        <span v-if="log.errors">{{ log.errors }} 个错误</span>
        <button @click="expandedLogs = true">查看详情</button>
        <button v-if="!log.external && browserEnabled && log.blocked" :disabled="v.busy" @click="runPreview(true)">
          允许资源并重试
        </button>
      </div>
      <div class="viewport">
        <img
          v-if="v.frame"
          ref="image"
          :src="'data:image/jpeg;base64,' + v.frame.image"
          :alt="v.frame.title || '网页视图'"
          tabindex="0"
          draggable="false"
          @keydown="key"
          @click="click"
          @wheel.prevent="wheel"
          @paste.prevent="act('type', { text: $event.clipboardData?.getData('text/plain') || '' })"
        />
        <div class="empty" v-else>
          <Globe :size="32" />
          <b>
            {{
              v.busy
                ? '正在加载…'
                : v.preview
                  ? '检查代码后点击运行预览'
                  : v.available
                    ? '在地址栏输入网址或搜索词'
                    : '未找到 Chromium 浏览器'
            }}
          </b>
          <p v-if="!v.available">在服务端安装 Chromium、Chrome 或 Edge 后重试。</p>
        </div>
      </div>
      <div v-if="log" class="preview-report">
        <button :aria-expanded="expandedLogs" @click="expandedLogs = !expandedLogs">
          控制台 ({{ log.lines.length }})
        </button>
        <span v-if="log.external">{{ log.requests }} 次请求 · {{ bytes(log.bytes) }}</span>
        <span class="grow" />
        <button v-if="log.external" :disabled="v.busy" @click="runPreview(false)">离线重载</button>
        <button :disabled="v.busy" @click="runPreview(log.external)">重新运行</button>
        <button v-if="log.lines.length" :disabled="v.busy" @click="act('clear-console')">清空控制台</button>
      </div>
      <div class="console" v-if="log && expandedLogs">
        <p v-if="!log.lines.length">暂无控制台消息</p>
        <p v-if="log.discarded">已省略较早的 {{ log.discarded }} 条消息。</p>
        <div v-for="(line, index) in log.lines" :key="index" :class="line.kind">
          <b>{{ line.kind }}</b>
          <span v-if="line.site">{{ line.site }}</span>
          <span v-if="line.line">L{{ line.line }}{{ line.column ? ' · ' + line.column : '' }}</span>
          <pre>{{ line.text }}</pre>
        </div>
      </div>
      <form class="typebar" v-if="v.frame" @submit.prevent="insert">
        <input
          class="grow"
          v-model="input"
          placeholder="点选网页输入框后，在此输入中文或长文本"
          aria-label="向网页输入文字"
          autocomplete="off"
        />
        <button type="submit" :disabled="!input">输入</button>
        <button type="button" @click="act('key', { text: 'Enter' })">回车</button>
      </form>
    </template>
  </aside>
</template>
<style scoped>
.asset-permission {
  display: flex;
  align-items: center;
  gap: 6px;
  margin: 0 0 10px;
}
.asset-permission input {
  width: auto;
}
.preview-report {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  padding: 5px 12px;
  border-block: 1px solid var(--border);
  font-size: 12px;
  color: var(--muted);
}
.preview-report button {
  color: var(--accent);
}
.console {
  flex: 0 1 220px;
  max-height: 32dvh;
  min-height: 40px;
  overflow: auto;
  font-size: 12px;
  user-select: text;
  background: var(--soft);
}
.console div,
.console p {
  padding: 8px 12px;
  border-bottom: 1px solid var(--border);
}
.console pre {
  margin: 3px 0;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: 12px/1.55 var(--mono);
}
.console :is(.error, .exception, .blocked) {
  color: var(--danger);
}
.console :is(.warning, .warn) {
  color: var(--warn, var(--text));
}
.browser-panel > header {
  flex-wrap: wrap;
}
.browser-panel {
  position: fixed;
  inset: var(--bar, 50px) 0 0 auto;
  width: clamp(480px, 48vw, 980px);
  max-width: 100vw;
  display: flex;
  flex-direction: column;
  background: var(--surface);
  border-left: 1px solid var(--border);
  font-size: 13px;
  z-index: 25;
  box-shadow: -8px 8px 32px #1428251a;
}
.browser-panel.full {
  width: 100vw;
}
header,
nav,
.tab,
.address,
.typebar,
.entry,
.import {
  display: flex;
  gap: 4px;
  align-items: center;
}
nav {
  overflow-x: auto;
  flex: none;
  padding: 4px 10px;
  background: var(--soft);
}
header,
.address,
.typebar {
  padding: 8px 12px;
  border-block: 1px solid var(--border);
}
button {
  display: inline-flex;
  gap: 5px;
  align-items: center;
  background: none;
  border: 0;
  padding: 6px;
  border-radius: 6px;
  white-space: nowrap;
  font-size: 12px;
  color: var(--text);
}
button:hover:not(:disabled) {
  background: var(--hover);
}
button.primary {
  color: var(--on-accent);
  background: var(--accent);
}
button.secondary {
  border: 1px solid var(--border);
  padding: 7px 10px;
}
.tab {
  max-width: 180px;
  background: var(--soft);
  border-radius: 7px;
}
.tab.active {
  background: var(--surface);
  color: var(--accent);
}
.tab button:first-child,
.favorites button {
  display: block;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  min-width: 80px;
  max-width: 182px;
  text-align: left;
}
.grow,
.viewport,
.source textarea {
  min-width: 0;
  flex: 1;
}
.body,
.source {
  padding: 18px;
  overflow: auto;
  min-height: 0;
}
.source {
  display: flex;
  flex-direction: column;
  flex: 1;
}
.source textarea {
  font:
    13px/1.6 ui-monospace,
    monospace;
  resize: none;
  white-space: pre;
}
.body > * {
  margin-bottom: 12px;
}
.body label,
.entry .grow {
  display: flex;
  gap: 7px;
  align-items: center;
}
.entry .grow {
  align-items: flex-start;
  flex-direction: column;
  overflow: hidden;
}
.entry b,
.entry small {
  overflow: hidden;
  text-overflow: ellipsis;
  width: 100%;
  text-align: left;
}
.problem {
  color: var(--danger);
  padding: 8px;
  overflow-wrap: anywhere;
}
p,
small {
  color: var(--muted);
  line-height: 1.6;
}
.viewport {
  display: grid;
  place-items: center;
  min-height: 0;
  background: var(--soft);
  overflow: auto;
}
.viewport img {
  max-width: 100%;
  cursor: default;
  display: block;
  box-shadow: 0 1px 5px #1428251f;
}
.empty {
  text-align: center;
  color: var(--muted);
  display: grid;
  justify-items: center;
  gap: 12px;
}
</style>
