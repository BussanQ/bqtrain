<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { ArrowUpRight, Download, Pause, Play, RefreshCw, Terminal } from 'lucide-vue-next'
import { api, confirmAction, download, engine, external, navigate, saveText } from '../api'
import { bytes, date, errorText, useAction, useLoad } from './common'

type LogSource = {
  id: string
  family: string
  label: string
  size_bytes: number
  modified_at: number
  is_current: boolean
}
type LogReply = {
  lines: string[]
  cursor?: string
  reset: boolean
  status: string
  reason?: string
  more_pending?: boolean
  dropped_bytes?: number
  file_logging_disabled?: boolean
  size_bytes?: number
}
type Release = {
  current_version?: string
  latest_version?: string
  install_source?: string
  update_available?: boolean
  release_notes_url?: string
  checked_at?: string
  reason?: string
  error?: string
}
const root = '/api/settings/debug/logs'
const sources = ref<LogSource[]>([]),
  source = ref(''),
  search = ref(''),
  status = ref<LogReply>(),
  lines = ref<string[]>([])
const release = ref<Release>(),
  versions = ref<Record<string, string>>({}),
  health = ref(''),
  logError = ref(''),
  tail = ref(false)
const consoleBox = ref<HTMLElement>(),
  checking = ref(false)
const { busy, perform } = useAction()
let requestID = 0
const display = computed(() =>
  lines.value.filter(
    (line) => !search.value.trim() || line.toLowerCase().includes(search.value.trim().toLowerCase())
  )
)
const current = computed(() => sources.value.find((x) => x.id === source.value))
const redact = (line: string) =>
  /password|authorization|bearer |credential|secret|[?&](token|key)=|(access|refresh|api|hf)[_-]?(key|token)|sk-[a-z0-9_-]{12,}|hf_[a-z0-9]{12,}/i.test(
    line
  )
    ? '[已隐藏凭据相关日志]'
    : line
async function read(reset = false) {
  if (!source.value) return
  const id = ++requestID
  const params = new URLSearchParams({ source: source.value, lines: '500' })
  if (!reset && status.value?.cursor) params.set('cursor', status.value.cursor)
  try {
    const data = await api<LogReply>(root + '?' + params)
    if (id !== requestID) return
    const el = consoleBox.value
    const bottom = reset || !el || el.scrollHeight - el.scrollTop - el.clientHeight < 32
    const previous = reset || data.reset ? [] : lines.value
    lines.value = [...previous, ...(data.lines || []).map(redact)].slice(-2500)
    status.value = { ...data, lines: [] }
    logError.value = data.status === 'ok' ? '' : data.reason || data.status
    await nextTick()
    if (bottom && consoleBox.value) consoleBox.value.scrollTop = consoleBox.value.scrollHeight
  } catch (e) {
    if (id === requestID) logError.value = errorText(e)
  }
}
watch(source, () => {
  status.value = undefined
  lines.value = []
  void read(true)
})
const { loading, error, reload } = useLoad(async () => {
  const [r, h, m, s] = await Promise.all([
    api<Release>('/api/studio/install-source').catch(() => undefined),
    api('/api/health').catch(() => null),
    api('/api/system/live').catch(() => null),
    api<{ sources: LogSource[] }>(root + '/sources').catch((e) => {
      logError.value = errorText(e)
      return null
    }),
  ])
  release.value = r
  health.value = h?.status || '未知'
  versions.value = Object.fromEntries(
    Object.entries(m?.software || {}).filter(([_, v]) => typeof v === 'string' && !!v)
  ) as Record<string, string>
  if (!s) return
  sources.value = s.sources
  const selected =
    s.sources.find((x) => x.id === source.value) || s.sources.find((x) => x.is_current) || s.sources[0]
  if (selected?.id === source.value) await read(true)
  else source.value = selected?.id || ''
})
useLoad(async () => {
  if (tail.value && !loading.value) await read()
}, 3000)
function checkRelease() {
  perform(async () => {
    checking.value = true
    try {
      release.value = await api<Release>('/api/studio/update-status')
    } finally {
      checking.value = false
    }
  })
}
function archive() {
  perform(async () => {
    if (
      await confirmAction(
        '日志包可能包含服务端文件路径、使用记录及其他敏感信息。导出到本机后，请先检查内容再分享。',
        '导出诊断日志？'
      )
    )
      await download(root + '/export', 'studio-logs-' + new Date().toISOString().slice(0, 10) + '.zip')
  })
}
</script>
<template>
  <div class="stack">
    <section class="panel stack">
      <div class="between">
        <h2>运行时信息</h2>
        <button class="secondary" :disabled="loading" @click="reload">
          <RefreshCw :size="14" :class="{ spin: loading }" />
          刷新
        </button>
      </div>
      <div class="between">
        <b>Unsloth Studio {{ release?.current_version }}</b>
        <span class="badge">{{ health === 'healthy' ? '运行正常' : health }}</span>
      </div>
      <div class="stack environment">
        <div class="between" v-if="release?.install_source">
          <span>安装来源</span>
          <code>{{ release.install_source }}</code>
        </div>
        <div class="between" v-if="!engine?.config.remote">
          <span>解释器</span>
          <code>{{ engine?.python }}</code>
        </div>
        <div class="between" v-for="(v, k) in versions" :key="k">
          <span>{{ k }}</span>
          <code>{{ v }}</code>
        </div>
      </div>
      <div class="tools">
        <button class="secondary" :disabled="busy" @click="checkRelease">
          <RefreshCw :size="14" :class="{ spin: checking }" />
          检查 Studio 更新
        </button>
        <button v-if="release?.release_notes_url" @click="external(release.release_notes_url)">
          版本说明
          <ArrowUpRight :size="14" />
        </button>
        <button @click="navigate('runtime')">
          <Terminal :size="14" />
          运行环境
        </button>
      </div>
      <p class="hint" v-if="release?.latest_version">
        {{ release.update_available ? '新版本可用 · ' + release.latest_version : '当前 Studio 已是最新版本' }} ·
        {{ date(release.checked_at) }}
      </p>
      <p v-if="release?.error || error" class="failure">{{ release?.error || error }}</p>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>服务日志</h2>
        <button class="secondary" @click="archive" :disabled="busy || !sources.length">
          <Download :size="14" />
          导出日志包
        </button>
      </div>
      <p v-if="logError" class="failure">{{ logError }}</p>
      <p v-if="!sources.length && !logError" class="hint">
        {{ loading ? '正在读取日志源' : '服务没有可读取的日志' }}
      </p>
      <template v-if="sources.length">
        <select v-model="source" aria-label="日志来源">
          <option v-for="s of sources" :key="s.id" :value="s.id">
            {{ s.is_current ? '当前 · ' : '' }}{{ s.label }}
          </option>
        </select>
        <div class="tools">
          <input type="search" placeholder="筛选当前日志" v-model="search" />
          <button class="secondary" @click="tail = !tail">
            <component :is="tail ? Pause : Play" :size="13" />
            {{ tail ? '暂停跟踪' : '实时跟踪' }}
          </button>
          <button class="icon" title="读取最新内容" @click="read(true)"><RefreshCw :size="15" /></button>
        </div>
        <pre class="code console" ref="consoleBox">{{ display.join('\n') || '暂无匹配内容' }}</pre>
        <div class="between">
          <span class="hint">
            {{ display.length }} / {{ lines.length }} 行 · {{ bytes(status?.size_bytes || current?.size_bytes) }} ·
            最多保留最近 2500 行
          </span>
          <button
            class="flat-btn"
            :disabled="!display.length"
            @click="saveText('studio-selection.log', display.join('\n'))"
          >
            保存筛选结果
          </button>
        </div>
        <p class="hint">窗口会隐藏含常见凭据字段的行。日志包由服务直接导出，分享前请检查敏感内容。</p>
      </template>
    </section>
  </div>
</template>
<style scoped>
.environment {
  gap: 7px;
  font-size: 12px;
}
.environment .between span {
  flex-shrink: 0;
  color: var(--muted);
}
.environment code {
  font: 12px var(--mono);
  overflow-wrap: anywhere;
  text-align: right;
}
.console {
  height: 33vh;
  min-height: 175px;
  tab-size: 2;
  overflow-wrap: anywhere;
}
select {
  min-width: 0;
  text-overflow: ellipsis;
}
</style>
