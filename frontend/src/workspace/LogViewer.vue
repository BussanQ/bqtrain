<script setup lang="ts">
import { computed, ref, nextTick, watch, onBeforeUnmount, onActivated, onDeactivated } from 'vue'
import { ArrowDownToLine, Copy, Folder, RefreshCw } from 'lucide-vue-next'
import { api, copy, desktop, download, saveText } from '../api'
import { browserMode, accountKey } from '../web'
import { label } from '../language'
import { useAction, useLoad } from './common'

interface Source {
  id: string
  current: boolean
  file?: string
  count?: number
}
interface Page {
  session: string
  source: string
  directory: string
  file?: string
  sources: Source[]
  current: boolean
  disabled: boolean
  failed: boolean
  lines: string[]
  next?: number
  more?: boolean
  replace?: boolean
  skipped?: number
  truncated?: boolean
}
const names: Record<string, string> = {
  service: 'Go 服务',
  engine: '推理引擎',
  training: '训练进程',
  media: '媒体处理',
  export: '模型导出',
}
const base = '/api/access/diagnostics'
const key = ref('service'),
  filter = ref(''),
  follow = ref(true)
const file = ref<Page>(),
  viewer = ref<HTMLElement>(),
  lines = ref<string[]>([])
const dropped = ref(0)
const { busy, perform } = useAction()
let stored: { wrap?: boolean; mode?: string } = {}
try {
  stored = JSON.parse(localStorage.getItem(accountKey('log-view')) || '{}') || {}
} catch {}
const mode = ref(['live', 'interval', 'manual'].includes(stored.mode || '') ? stored.mode! : 'live')
const wrap = ref(stored.wrap !== false)
watch([mode, wrap], () => {
  try {
    localStorage.setItem(accountKey('log-view'), JSON.stringify({ mode: mode.value, wrap: wrap.value }))
  } catch {}
})
const shown = computed(() => {
  const term = filter.value.trim().toLowerCase()
  return term ? lines.value.filter((line) => line.toLowerCase().includes(term)) : lines.value
})
const path = computed(() => {
  const dir = file.value?.directory || ''
  return dir + (file.value?.file ? (dir.includes('\\') ? '\\' : '/') + file.value.file : '')
})
function jump() {
  if (viewer.value) viewer.value.scrollTop = viewer.value.scrollHeight
  follow.value = true
}
function scroll() {
  const v = viewer.value
  if (v) follow.value = v.scrollHeight - v.scrollTop - v.clientHeight < 28
}
let request: AbortController | undefined
let next = 0
const { loading, error, reload } = useLoad(async () => {
  const source = key.value,
    old = file.value
  const cursor = source === old?.source ? old.next || 0 : 0
  const params = new URLSearchParams({ source, session: old?.session || '', after: String(cursor) })
  const controller = new AbortController()
  request = controller
  const timeout = window.setTimeout(() => controller.abort(), 10000)
  try {
    const data = await api<Page>(base + '?' + params, undefined, 'GET', undefined, controller.signal)
    if (source !== key.value || controller.signal.aborted) return
    file.value = data
    if (data.replace) {
      lines.value = []
      dropped.value = 0
    }
    const merged = lines.value.concat(data.lines)
    dropped.value += (data.skipped || 0) + Math.max(0, merged.length - 3000)
    lines.value = merged.slice(-3000)
    if (follow.value) await nextTick(jump)
  } finally {
    next = Date.now() + (mode.value === 'live' ? 700 : 3000)
    window.clearTimeout(timeout)
    if (request === controller) request = undefined
  }
}, 0)
let active = true
onActivated(() => {
  active = true
})
onDeactivated(() => {
  active = false
  request?.abort()
})
const timer = window.setInterval(() => {
  if (
    active &&
    !document.hidden &&
    !loading.value &&
    mode.value !== 'manual' &&
    file.value?.current !== false &&
    (file.value?.more || Date.now() >= next)
  )
    void reload()
}, 350)
onBeforeUnmount(() => {
  window.clearInterval(timer)
  request?.abort()
})
watch(key, () => {
  request?.abort()
  follow.value = true
  lines.value = []
  file.value = undefined
  dropped.value = 0
  void reload()
})
watch(filter, () => {
  if (follow.value) void nextTick(jump)
})
</script>
<template>
  <section class="panel stack log-viewer">
    <div class="between">
      <h2>运行日志</h2>
      <span class="badge" :class="{ tinted: file?.current && mode !== 'manual' }">
        {{
          file && !file.current ? '历史会话' : mode === 'manual' ? '已暂停' : mode === 'live' ? '实时' : '每 3 秒'
        }}
      </span>
    </div>
    <div class="tools">
      <label class="fill">
        日志来源
        <select v-model="key" aria-label="日志来源">
          <option v-for="item in file?.sources || []" :key="item.id" :value="item.id">
            {{ item.current ? label(names[item.id] || item.id) + ' · ' + (item.count || 0) : item.file }}
          </option>
        </select>
      </label>
      <label>
        刷新模式
        <select v-model="mode" :disabled="file?.current === false">
          <option value="live">实时</option>
          <option value="interval">每 3 秒</option>
          <option value="manual">手动</option>
        </select>
      </label>
      <button class="icon" title="立即刷新" :disabled="loading" @click="reload"><RefreshCw :size="15" /></button>
    </div>
    <div class="failure" v-if="error">
      {{ error }}
      <button
        @click="
          () => {
            key = 'service'
            reload()
          }
        "
      >
        返回服务日志
      </button>
    </div>
    <div class="hint" v-if="file?.disabled">
      文件日志已由 BQTRAIN_NO_FILE_LOG 关闭。当前仅保留本次运行的近期日志。
    </div>
    <div class="failure" v-else-if="file?.failed">日志目录不可用或写入失败，正在显示内存记录。</div>
    <div v-if="path && !file?.disabled" class="row">
      <code class="fill truncate" :title="path">{{ path }}</code>
      <button class="icon" title="复制路径" @click="copy(path)"><Copy :size="14" /></button>
      <button
        v-if="!browserMode"
        title="打开日志目录"
        class="icon"
        @click="
          perform(async () => {
            await desktop().OpenLogFolder?.()
          })
        "
      >
        <Folder :size="15" />
      </button>
    </div>
    <div class="tools">
      <input v-model="filter" class="fill" type="search" placeholder="筛选日志" />
      <label class="row">
        <input v-model="wrap" type="checkbox" />
        自动换行
      </label>
      <button type="button" :class="{ following: follow }" @click="jump">
        <ArrowDownToLine :size="14" />
        最新
      </button>
    </div>
    <pre class="code" ref="viewer" :class="{ wrap }" @scroll.passive="scroll">{{
      shown.join('\n') || (filter ? '没有匹配的日志行' : '暂无日志')
    }}</pre>
    <div class="between">
      <small>{{ shown.length }} / {{ lines.length }} 行</small>
      <small v-if="dropped">已省略 {{ dropped }} 行</small>
      <small v-if="file?.truncated">仅显示文件尾部</small>
      <small v-if="file?.more">仍有更多内容，刷新后继续读取</small>
    </div>
    <p class="hint">常见凭据已遮蔽。导出时只保留较大的日志文件末尾，分享前请检查路径、模型名称及私人内容。</p>
    <div class="tools">
      <button class="secondary" :disabled="!shown.length" @click="copy(shown.join('\n'))">复制可见日志</button>
      <button
        class="secondary"
        :disabled="!shown.length || busy"
        @click="perform(() => saveText('bqtrain.log', shown.join('\n')))"
      >
        另存可见日志
      </button>
      <button class="primary" :disabled="busy" @click="perform(() => download(base + '.zip', 'bqtrain-logs.zip'))">
        下载全部日志 ZIP
      </button>
    </div>
  </section>
</template>
<style scoped>
.tools {
  align-items: flex-end;
  gap: 12px;
}
.fill {
  flex: 1;
  min-width: 0;
}
.tools label:not(.row) {
  display: grid;
  gap: 5px;
  font-size: 12px;
  color: var(--muted);
}
select {
  max-width: 100%;
}
.log-viewer pre.code {
  height: clamp(210px, 36dvh, 490px);
  resize: vertical;
  min-height: 135px;
  max-height: 72dvh;
  overflow: auto;
  white-space: pre;
  user-select: text;
  font-size: 12px;
  line-height: 1.6;
  margin: 0;
}
.log-viewer pre.code.wrap {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.log-viewer small,
.log-viewer code {
  font-size: 12px;
  color: var(--muted);
  user-select: text;
}
.following {
  color: var(--accent);
}
</style>
