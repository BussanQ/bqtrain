<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  AlertCircle,
  ArrowDownToLine,
  ArrowUpRight,
  Cpu,
  Info,
  LoaderCircle,
  MemoryStick,
  RefreshCw,
  RotateCcw,
  Trash2,
} from 'lucide-vue-next'
import { api, studioConnected, confirmAction, engine, external, notify, startStudio } from '../api'
import { errorText, size } from './catalog'

interface Job {
  state: string
  phase?: string
  message?: string
  progress?: number
  error?: string
  activity?: string
  log?: string[]
  reload_required?: boolean
}
interface Llama {
  supported: boolean
  installed_tag?: string
  latest_tag?: string
  source_build?: boolean
  update_available: boolean
  update_size_bytes?: number
  backend_migration_available?: boolean
  from_backend?: string
  to_backend?: string
  job: Job
  audio?: { installed_tag?: string; latest_tag?: string }
  whisper?: { installed_tag?: string; latest_tag?: string }
}
interface Backend {
  backend?: string
  env_backend?: string
  reason?: string
  supported: boolean
  selection_applied: boolean
  backend_request: string
  options: {
    backend: string
    available: boolean
    applies_to_host: boolean
    unavailable_detail?: string
    resolved_backend?: string
    download_size_bytes?: number
  }[]
}
interface Managed {
  engine: string
  name: string
  version: string
  installed_version?: string
  installed: boolean
  in_use: boolean
  current: boolean
  can_rollback: boolean
  unsupported_reason?: string
  formats: string[]
  precisions: string[]
  job: Job
  download_bytes?: number
}
interface Budget {
  fraction: number
  default_fraction: number
  min_fraction: number
  max_fraction: number
  reload_required: boolean
  is_stored: boolean
}
interface Memory {
  keep_resident: boolean
  no_ram_reserve: boolean
  mlock_active: boolean
  memlock_limit_bytes?: number
  reload_required: boolean
}
const multi = ref('')
const original = ref('')
const budget = ref<Budget>()
const memory = ref<Memory>()
const fraction = ref(0)
const auto = ref(false)
const settingsBusy = ref(false)
const settingsError = ref('')
const llama = ref<Llama>()
const backend = ref<Backend>()
const choice = ref('')
const llamaBusy = ref(false)
const checkingRelease = ref(false)
const llamaError = ref('')
const changeLog = ref<{ changes: { summary: string }[]; release_url?: string; error?: string }>()
const engines = ref<Managed[]>([])
const enginesError = ref('')
const current = ref('')
const options = computed(() => backend.value?.options.filter((v) => v.applies_to_host) || [])
const selected = computed(() => options.value.find((v) => v.backend === choice.value))
const changing = computed(() => llama.value?.job.state === 'running' || llamaBusy.value)
const checkingBackend = computed(
  () => changing.value || (checkingRelease.value && (!!engine.value?.config.remote || studioConnected() && !!engine.value?.config.studioInference))
)
const ops = {
  install: '安装',
  repair: '修复',
  update: '更新',
  remove: '卸载',
  cancel: '取消安装',
  rollback: '回退',
}
let timer: number | undefined
let stopped = false
async function readSettings() {
  settingsError.value = ''
  try {
    const [m, b, t] = await Promise.all([
      api<Memory>('/api/settings/model-memory'),
      api<Budget>('/api/settings/vram-budget'),
      api<{ mode: string }>('/api/settings/multi-model'),
    ])
    memory.value = m
    budget.value = b
    auto.value = !b.is_stored
    fraction.value = Math.round(b.fraction * 100)
    original.value = multi.value = t.mode
  } catch (e) {
    settingsError.value = errorText(e)
  }
}
async function save() {
  if (!memory.value || !budget.value || settingsBusy.value) return
  if (
    original.value !== 'off' &&
    multi.value === 'off' &&
    !(await confirmAction('关闭多模型并存会卸载空闲的附加模型。继续？', '调整内存策略'))
  )
    return
  settingsBusy.value = true
  try {
    const { keep_resident, no_ram_reserve } = memory.value
    await api('/api/settings/model-memory', { keep_resident, no_ram_reserve }, 'PUT')
    await api('/api/settings/vram-budget', { fraction: auto.value ? null : fraction.value / 100 }, 'PUT')
    if (original.value !== multi.value) await api('/api/settings/multi-model', { mode: multi.value }, 'PUT')
    notify('已保存。内存策略将在下次加载模型时生效。')
  } catch (e) {
    notify(errorText(e), 'error')
  } finally {
    await readSettings()
    settingsBusy.value = false
  }
}
async function readBackend(suffix = '') {
  const value = await api<Backend>('/api/llama/backend' + suffix)
  backend.value = value
  choice.value = value.backend_request
}
async function check(force = true) {
  llamaError.value = ''
  checkingRelease.value = true
  try {
    const suffix = force ? '?force_refresh=true' : ''
    const [report] = await Promise.all([api<Llama>('/api/llama/update-status' + suffix), readBackend(suffix)])
    llama.value = report
    if (force) changeLog.value = undefined
  } catch (e) {
    llamaError.value = errorText(e)
  } finally {
    checkingRelease.value = false
    schedule()
  }
}
async function releaseNotes() {
  try {
    changeLog.value = await api('/api/llama/update-changelog')
  } catch (e) {
    notify(errorText(e), 'error')
  }
}
async function applyLlama(switching = false) {
  const native = !engine.value?.config.remote && !(studioConnected() && engine.value?.config.studioInference)
  const question = switching
    ? '切换到 ' + choice.value + ' 后端？' + (native ? ' 重新加载模型后生效。' : '')
    : native
      ? '安装官方新版 llama.cpp？已有版本会保留，重新加载模型后生效。'
      : '更新 llama.cpp 组件及相关语音运行时？'
  const directory = engine.value?.config.remote ? '' : engine.value?.llamaDir
  if (
    !(await confirmAction(
      question +
        (!native ? ' 此操作会替换本安装中的可执行文件，所有使用此运行时的用户都会受影响。' : '') +
        (directory ? '\n当前引擎目录为 ' + directory : ''),
      '更新推理环境'
    ))
  )
    return
  llamaBusy.value = true
  try {
    const result = await api<{ started: boolean; message?: string; reason?: string; job: Job }>(
      switching ? '/api/llama/backend' : '/api/llama/update',
      switching ? { backend: choice.value } : {}
    )
    if (!result.started) throw new Error(result.message || result.reason || '更新未启动。')
    if (llama.value) llama.value.job = result.job
    if (switching && native) {
      notify('后端设置已保存，重新加载模型后生效。')
      await readBackend()
    } else notify('推理组件更新已启动。')
  } catch (e) {
    notify(errorText(e), 'error')
  } finally {
    llamaBusy.value = false
    schedule()
  }
}
async function readEngines() {
  try {
    engines.value = await api<Managed[]>('/api/engines')
    enginesError.value = ''
  } catch (e) {
    enginesError.value = errorText(e)
  } finally {
    schedule()
  }
}
function schedule() {
  clearTimeout(timer)
  if (stopped) return
  const jobs = engines.value.some((en) => en.job.state === 'running')
  const checking = llama.value?.job.state === 'running'
  if (!jobs && !checking) return
  timer = window.setTimeout(() => {
    if (jobs && !current.value) void readEngines()
    if (checking && !llamaBusy.value && !checkingRelease.value) void check(false)
  }, 2000)
}
async function perform(en: Managed, op: keyof typeof ops) {
  const updating = op === 'update' || op === 'install' || op === 'repair'
  const path =
    '/api/engines/' +
    encodeURIComponent(en.engine) +
    (op === 'remove' ? '' : updating ? '/install?repair=' + (op === 'repair') : '/' + op)
  const message = ops[op] + ' ' + en.name + (updating ? ' ' + en.version : '') + '？'
  const effect =
    op === 'remove' ? '将删除此引擎的安装目录和相关托管缓存。' : updating ? '这会下载并在本机安装引擎组件。' : ''
  if (!(await confirmAction(message + effect, '管理推理引擎'))) return
  current.value = en.engine
  try {
    await api(path, op === 'remove' ? undefined : {}, op === 'remove' ? 'DELETE' : 'POST')
    await readEngines()
  } catch (e) {
    notify(errorText(e), 'error')
  } finally {
    current.value = ''
    schedule()
  }
}
onMounted(() => {
  void check(false)
  void readSettings()
  if (studioConnected()) void readEngines()
})
onBeforeUnmount(() => {
  stopped = true
  clearTimeout(timer)
})
</script>
<template>
  <section class="stack">
    <form class="panel stack" @submit.prevent="save">
      <div class="row">
        <span class="mark"><MemoryStick :size="18" /></span>
        <h2 class="push">内存与并发</h2>
        <button class="secondary" :disabled="!memory || !budget || settingsBusy">保存策略</button>
      </div>
      <div v-if="settingsError" class="error-box">
        <AlertCircle :size="16" />
        {{ settingsError }}
        <button type="button" class="link" @click="readSettings">重试</button>
      </div>
      <template v-if="memory && budget">
        <div class="fields">
          <label class="field">
            同时保留多个模型
            <select v-model="multi">
              <option value="off">关闭，只保留一个模型</option>
              <option value="fit">内存足够时保留</option>
              <option value="always">始终尝试保留</option>
            </select>
          </label>
          <div class="field">
            <label class="row">
              显存预算
              <span class="push" />
              <span v-if="!auto">{{ fraction }}%</span>
              <span class="check">
                <input type="checkbox" v-model="auto" />
                跟随运行时
              </span>
            </label>
            <input
              aria-label="显存预算百分比"
              :disabled="auto"
              type="range"
              :min="Math.ceil(budget.min_fraction * 100)"
              :max="Math.floor(budget.max_fraction * 100)"
              step="1"
              v-model.number="fraction"
            />
            <span class="hint">当前使用 {{ Math.round(budget.fraction * 100) }}% 的可用显存做加载预算。</span>
          </div>
          <label class="check">
            <input type="checkbox" v-model="memory.keep_resident" :disabled="memory.no_ram_reserve" />
            锁定权重，减少换页
          </label>
          <label class="check">
            <input type="checkbox" v-model="memory.no_ram_reserve" />
            不预留系统内存
          </label>
        </div>
        <p class="hint" v-if="memory.no_ram_reserve">不预留系统内存时，模型锁定将停用。</p>
        <p class="hint" v-else-if="memory.mlock_active && memory.memlock_limit_bytes">
          系统可锁定上限 {{ size(memory.memlock_limit_bytes) }}
        </p>
        <div class="note" v-if="memory.reload_required || budget.reload_required">
          <Info :size="15" />
          已加载的模型需要重新加载才能使用新策略。
        </div>
      </template>
    </form>
    <article class="panel stack">
      <div class="row">
        <span class="mark"><Cpu :size="18" /></span>
        <div class="push">
          <h2>llama.cpp</h2>
          <p class="hint">GGUF 推理 · {{ backend?.backend || '默认后端' }} {{ llama?.installed_tag }}</p>
        </div>
        <button class="secondary" :disabled="changing || checkingRelease" @click="check()">
          <RefreshCw :size="14" :class="{ spin: llamaBusy || checkingRelease }" />
          检查后端与更新
        </button>
      </div>
      <div v-if="llamaError" class="error-box">{{ llamaError }}</div>
      <template v-if="llama">
        <div class="wrap-row">
          <span v-if="llama.latest_tag" class="pill">最新版本 {{ llama.latest_tag }}</span>
          <span v-if="llama.audio?.installed_tag" class="pill">audio.cpp {{ llama.audio.installed_tag }}</span>
          <span v-if="llama.whisper?.installed_tag" class="pill">Whisper {{ llama.whisper.installed_tag }}</span>
          <span class="push" />
          <button class="link" @click="releaseNotes">查看变更</button>
          <button
            class="primary"
            v-if="llama.update_available || llama.backend_migration_available"
            :disabled="changing || checkingRelease"
            @click="applyLlama()"
          >
            <ArrowDownToLine :size="14" />
            更新{{ llama.update_size_bytes ? ' ' + size(llama.update_size_bytes) : '' }}
          </button>
          <span v-else class="hint">{{ llama.supported ? '暂未发现更新' : '当前安装不支持自动更新' }}</span>
        </div>
        <div v-if="changeLog" class="changes">
          <p class="hint" v-for="change in changeLog.changes" :key="change.summary">{{ change.summary }}</p>
          <p class="hint" v-if="!changeLog.changes.length">{{ changeLog.error || '此版本暂无变更说明。' }}</p>
          <button
            v-if="changeLog.release_url"
            class="link"
            @click="external(changeLog.release_url).catch((e) => notify(errorText(e), 'error'))"
          >
            发布页
            <ArrowUpRight :size="13" />
          </button>
        </div>
        <p v-if="llama.job.message || llama.job.error" :class="llama.job.error ? 'bad' : 'hint'">
          {{ llama.job.error || llama.job.message }}
        </p>
        <progress
          v-if="llama.job.state === 'running'"
          aria-label="更新进度"
          :value="llama.job.progress ?? undefined"
          max="1"
        />
        <p class="hint" v-if="llama.job.reload_required">需重新加载模型。</p>
      </template>
      <div class="row" v-if="backend?.supported && !backend.env_backend && options.length">
        <select aria-label="llama.cpp 后端" class="push" v-model="choice" :disabled="checkingBackend">
          <option
            v-for="option in options"
            :key="option.backend"
            :value="option.backend"
            :disabled="!option.available"
            :title="option.unavailable_detail"
          >
            {{ option.backend === 'auto' ? '自动选择' : option.backend.toUpperCase() }}
            {{ option.resolved_backend || '' }}
            {{ option.download_size_bytes ? ' · ' + size(option.download_size_bytes) : '' }}
          </option>
        </select>
        <button
          class="secondary"
          :disabled="
            checkingBackend || !selected?.available || (choice === backend.backend_request && backend.selection_applied)
          "
          @click="applyLlama(true)"
        >
          切换后端
        </button>
      </div>
      <p class="hint" v-if="backend?.env_backend">
        环境变量固定使用 {{ backend.env_backend }}，无法在此处切换。
      </p>
    </article>
    <header class="row">
      <h2 class="push">可选引擎</h2>
      <button class="icon" aria-label="刷新引擎" title="刷新引擎" @click="readEngines">
        <RefreshCw :size="15" />
      </button>
    </header>
    <button
      class="secondary"
      v-if="!engine?.config.remote && !engine?.pid"
      @click="
        startStudio().then((ok) => {
          if (ok) void readEngines()
        })
      "
    >
      启动 Studio 管理其他引擎
    </button>
    <div class="error-box" v-if="enginesError">{{ enginesError }}</div>
    <article v-for="en in engines" :key="en.engine" class="panel engine">
      <div class="wrap-row">
        <h3>{{ en.name }}</h3>
        <span class="pill" :class="{ positive: en.installed }">
          {{
            en.in_use
              ? '使用中'
              : en.installed
                ? '已安装 ' + en.installed_version
                : en.unsupported_reason
                  ? '不可用'
                  : '未安装'
          }}
        </span>
        <span class="push" />
        <LoaderCircle v-if="current === en.engine" class="spin" :size="15" />
        <button
          v-if="en.job.state === 'running'"
          class="secondary"
          :disabled="!!current"
          @click="perform(en, 'cancel')"
        >
          取消安装
        </button>
        <template v-else>
          <button
            v-if="en.can_rollback"
            class="secondary"
            :disabled="en.in_use || !!current"
            @click="perform(en, 'rollback')"
          >
            <RotateCcw :size="14" />
            回退
          </button>
          <button
            v-if="!en.unsupported_reason"
            class="secondary"
            :disabled="en.in_use || !!current"
            @click="perform(en, en.current ? 'repair' : en.installed ? 'update' : 'install')"
          >
            {{ en.current ? '修复' : en.installed ? '更新' : '安装' }} {{ en.version }}
          </button>
          <button
            v-if="en.installed"
            class="icon danger"
            :disabled="en.in_use || !!current"
            title="卸载引擎"
            aria-label="卸载引擎"
            @click="perform(en, 'remove')"
          >
            <Trash2 :size="15" />
          </button>
        </template>
      </div>
      <div class="meta">
        <span>{{ en.formats.join(' / ') }}</span>
        <span>{{ en.precisions.join(' / ') }}</span>
        <span v-if="en.download_bytes">下载 {{ size(en.download_bytes) }}</span>
      </div>
      <p v-if="en.unsupported_reason" class="hint">{{ en.unsupported_reason }}</p>
      <p v-if="en.job.message" :class="en.job.state === 'error' ? 'bad' : 'hint'">{{ en.job.message }}</p>
      <progress
        v-if="en.job.state === 'running'"
        aria-label="安装进度"
        :value="en.job.progress ?? undefined"
        max="1"
      />
      <details v-if="en.job.activity || en.job.log?.length">
        <summary>安装日志</summary>
        <pre>{{ en.job.log?.join('\n') }} {{ en.job.activity }}</pre>
      </details>
    </article>
  </section>
</template>
<style scoped>
input[type='range'] {
  width: 100%;
  accent-color: var(--accent);
}
.engine {
  display: grid;
  gap: 9px;
}
.changes,
pre {
  background: var(--soft);
  border-radius: 9px;
  max-height: 180px;
  overflow: auto;
  padding: 12px;
  font-family: var(--mono);
  font-size: 12px;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
.changes {
  display: grid;
  gap: 8px;
}
</style>
