<script setup lang="ts">
import Engines from '../models/Engines.vue'
import { browserMode, remote } from '../web'
import ServerTraining from './ServerTraining.vue'
import WorkspaceLocation from './WorkspaceLocation.vue'
import WindowsPaths from './WindowsPaths.vue'
import TrainingInstall from './TrainingInstall.vue'
import { label, diagnostic } from '../words'
import { pendingEngineWrites } from '../models/engineChoice'
import { computed, onActivated, onDeactivated, onMounted, onUnmounted, ref, watch } from 'vue'
import {
  CheckCircle2,
  Clipboard,
  Download,
  FolderOpen,
  Loader2,
  Play,
  RefreshCw,
  Square,
  Terminal,
  ChevronRight,
} from 'lucide-vue-next'
import {
  alertError,
  api,
  confirmAction,
  copy,
  desktop,
  engine,
  navigate,
  notify,
  pick,
  refreshState,
  route,
  saveText,
  type Config,
} from '../api'

interface RuntimeInfo {
  python: string
  backend: string
  versions: Record<string, string>
  missing: string[]
  optional: string[]
}
const checking = ref(false)
const installed = ref<RuntimeInfo>()
watch(
  () => engine.value?.base,
  () => {
    installed.value = undefined
  }
)
async function probeTraining() {
  const base = engine.value?.base
  checking.value = true
  try {
    const info = await api<RuntimeInfo>('/api/train/runtime', {}, 'POST')
    if (base === engine.value?.base) installed.value = info
  } catch (e) {
    alertError(e)
  } finally {
    checking.value = false
  }
}
const draft = ref<Config>({ tools: true, python: '', shareHub: false })
const busy = ref(false),
  logs = ref<string[]>([])
const phase = computed(() => engine.value?.phase)
const running = computed(() => phase.value === 'running')
const active = computed(() => ['running', 'starting', 'installing'].includes(phase.value || ''))
const progress = computed(() => ['starting', 'installing', 'stopping'].includes(phase.value || ''))
const desc = computed(
  () =>
    ({
      starting: '正在启动',
      installing: '正在安装依赖',
      stopping: '正在停止',
      error: '启动失败',
      running: '运行中',
      stopped: '服务已停止',
    })[phase.value || 'stopped']
)
const logBox = ref<HTMLElement>()
const config = computed<Config>(() => ({
  ...draft.value,
  llamaDir: running.value ? engine.value?.config.llamaDir : draft.value.llamaDir,
}))
const changed = computed(() => JSON.stringify(config.value) !== JSON.stringify(engine.value?.config))
watch(
  () => JSON.stringify({ ...engine.value?.config, llamaDir: undefined }),
  () => {
    if (engine.value) {
      draft.value = { ...engine.value.config }
    }
  },
  { immediate: true }
)
watch(
  () => engine.value?.config.llamaDir,
  (path) => {
    draft.value.llamaDir = path
  }
)
let interval = 0
async function read() {
  if (!window.go && !browserMode) return
  const data = await desktop()
    .Logs()
    .catch(() => [])
  if (data.at(-1) === logs.value.at(-1) && data.length === logs.value.length) return
  const el = logBox.value
  const bottom = !el || el.scrollHeight - el.scrollTop - el.clientHeight < 34
  logs.value = data
  if (bottom)
    requestAnimationFrame(() => {
      if (logBox.value) logBox.value.scrollTop = logBox.value.scrollHeight
    })
}
function start() {
  stop()
  read()
  interval = window.setInterval(read, 1350)
}
function stop() {
  clearInterval(interval)
}
onMounted(start)
onActivated(start)
onUnmounted(stop)
onDeactivated(stop)
async function perform(action: 'start' | 'stop' | 'install' | 'repair' | 'llama' | 'save') {
  if (busy.value) return
  busy.value = true
  try {
    await pendingEngineWrites()
    const go = desktop()
    const install = action === 'install' || action === 'llama' || action === 'repair'
    const planned = { ...config.value }
    if (action === 'install' || action === 'repair') planned.python = ''
    if (action === 'repair') planned.trainingBackend = engine.value?.trainingInstall?.repair || 'auto'
    if (action === 'llama') planned.llamaDir = ''
    if (action === 'start' || action === 'save' || install) {
      await go.ValidateConfig(planned)
    }
    if (install) {
      const engineOnly = action === 'llama'
      const body =
        action === 'repair'
          ? label('将使用 uv 创建并验证新的独立环境。原环境与工作区数据会保留，安装可能需要数 GB 空间。') +
            ' ' +
            String(planned.trainingBackend).toUpperCase()
          : engineOnly
            ? '从 llama.cpp 官方仓库下载并校验适合本机的版本。完成后将切换到 BQTrain 专用目录中的引擎，保留原来的安装。'
            : '使用 uv 在 BQTrain 专用目录下载并安装独立的 Python 环境与训练库，目标为' +
              (engine.value?.trainingFlavors?.find((o) => o.id === (planned.trainingBackend || 'auto'))?.name ||
                '自动检测') +
              '，可能占用数 GB 磁盘。原有 Python 环境不会被删除。'
      if (
        !(await confirmAction(
          body + ' 安装成功后会应用当前本机配置并启动服务。',
          engineOnly ? '安装独立 llama.cpp？' : action === 'repair' ? '修复训练环境？' : '安装独立运行时？'
        ))
      )
        return
    }
    if (active.value) {
      if (
        !(await confirmAction(
          phase.value === 'installing'
            ? '将取消本次组件安装并移除未完成的下载。'
            : '应用新配置将重启本地服务，中断未完成的训练、推理、下载及定时任务。',
          phase.value === 'installing' ? '取消安装？' : '停止当前服务？'
        ))
      )
        return
      await go.Stop()
    }
    if (action === 'stop') return
    if (install) {
      await go.Install(action === 'llama' ? 'llama' : action === 'repair' ? 'repair' : 'training', planned)
      return
    }
    await go.Configure(config.value)
    if (action === 'start') {
      await go.Start()
    } else notify('已保存运行配置')
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
    await refreshState()
    read()
  }
}
async function browse() {
  const p = await pick('file', '选择训练 Python 解释器')
  if (p) draft.value.python = p
}
</script>
<template>
  <div class="page runtime" v-if="engine">
    <div class="page-head">
      <div>
        <h1>运行环境</h1>
        <p class="muted">Go 管理本机网关、训练、导出和定时任务。训练库在任务执行时按需加载。</p>
      </div>
      <button class="secondary" @click="desktop().OpenHome()">
        <FolderOpen :size="16" />
        数据目录
      </button>
    </div>
    <section class="panel engine">
      <div class="engine-head">
        <div class="engine-icon">
          <Loader2 v-if="progress" class="spin" />
          <CheckCircle2 v-else-if="running" />
          <Terminal v-else />
        </div>
        <div class="grow">
          <h2>
            {{ browserMode ? '独立 Go 服务' : '本机 Go 网关' }} ·
            {{ desc }}
          </h2>
          <div class="row detail">
            <span class="truncate">{{ engine.home }}</span>
          </div>
        </div>
        <button v-if="running && route.page === 'runtime'" @click="navigate('chat')">
          进入对话
          <ChevronRight :size="15" />
        </button>
        <button
          class="secondary"
          v-if="!browserMode && ((active && !progress) || phase === 'installing')"
          :disabled="busy"
          @click="perform('stop')"
        >
          <Square :size="14" />
          {{ phase === 'installing' ? '取消安装' : '停止' }}
        </button>
        <button v-if="!active" class="primary" :disabled="busy || progress" @click="perform('start')">
          <Play :size="15" />
          启动服务
        </button>
      </div>
      <template v-if="running">
        <div class="between service">
          <div>
            <h2>本机推理 · {{ engine.modelLoading ? '加载中' : engine.modelCount ? '运行中' : '未加载模型' }}</h2>
            <p>{{ engine.modelCount || 0 }} 个原生模型驻留，加载时启动，卸载时停止。</p>
          </div>
          <button v-if="!engine.ownerLocked" class="secondary" @click="navigate('settings', { tab: 'inference' })">
            推理与资源
          </button>
          <button class="secondary" @click="navigate('models')">管理模型</button>
        </div>
        <div class="between service">
          <div>
            <h2>训练与导出 · {{ engine.pid ? '运行中' : engine.python ? '待命' : '未配置训练环境' }}</h2>
            <p v-if="engine.pid">计算进程 PID {{ engine.pid }}</p>
            <p v-else>{{ engine.python || '安装训练依赖后即可提交任务。浏览记录无需 Python。' }}</p>
          </div>
          <button class="secondary" v-if="engine.python" :disabled="checking" @click="probeTraining">
            {{ checking ? '正在检查…' : '检查训练库' }}
          </button>
          <button class="secondary" @click="navigate('train')">新建训练</button>
        </div>
        <div v-if="installed" class="stack">
          <h3>Python {{ installed.python }} · {{ installed.backend.toUpperCase() }}</h3>
          <p class="warn" v-if="installed.missing.length">未找到基础组件 {{ installed.missing.join('、') }}</p>
          <div class="row" style="flex-wrap: wrap">
            <span class="badge" v-for="(v, name) in installed.versions" :key="name">{{ name }} {{ v }}</span>
          </div>
          <p class="hint" v-if="installed.optional.length">
            未安装的可选组件有 {{ installed.optional.join('、') }}。
          </p>
          <p class="hint">以上版本来自当前解释器的安装记录。实际训练还取决于驱动、设备和模型兼容性。</p>
        </div>
      </template>
      <p class="warn" v-if="engine.error">{{ diagnostic(engine.error) }}</p>
    </section>
    <WorkspaceLocation v-if="!browserMode" />
    <WindowsPaths />
    <section class="panel stack" v-if="!browserMode">
      <h2>本机训练环境</h2>
      <label>
        Python 解释器
        <span class="row">
          <input
            v-model="draft.python"
            :placeholder="engine.python ? '自动识别 · ' + engine.python : '选择已安装训练库的 Python'"
            list="py-list"
          />
          <button class="secondary" @click.prevent="browse">
            <FolderOpen :size="15" />
            选择
          </button>
        </span>
      </label>
      <datalist id="py-list"><option v-for="p in engine.candidates" :value="p" :key="p" /></datalist>
      <label class="check">
        <input v-model="draft.tools" type="checkbox" />
        允许聊天和定时任务使用工具
      </label>
      <div>
        <label class="check">
          <input v-model="draft.shareHub" type="checkbox" />
          使用系统 Hugging Face 模型缓存
        </label>
        <p>默认将新下载写入独立缓存。模型库也会列出在其他位置发现的已有权重。开启后，新下载也会写入共享缓存。</p>
      </div>
      <details>
        <summary>模型缓存目录</summary>
        <div class="stack" style="margin-top: 14px">
          <label v-if="!draft.shareHub">
            Hugging Face 模型缓存目录
            <span class="row">
              <input v-model.trim="draft.cacheDir" placeholder="使用独立缓存" />
              <button
                class="secondary"
                @click.prevent="
                  pick('directory', '选择模型缓存目录').then((x) => {
                    if (x) draft.cacheDir = x
                  })
                "
              >
                选择
              </button>
            </span>
          </label>
          <p>留空使用默认目录。更改后请应用并重启，已有文件需要自行迁移。</p>
        </div>
      </details>
      <label v-if="engine.canInstall && engine.trainingFlavors?.length">
        安装目标
        <select
          :value="draft.trainingBackend || 'auto'"
          @change="draft.trainingBackend = ($event.target as HTMLSelectElement).value"
          :disabled="busy || progress"
        >
          <option v-for="option in engine.trainingFlavors" :value="option.id" :key="option.id">
            {{ label(option.name) }}
          </option>
        </select>
      </label>
      <TrainingInstall
        :plan="engine.trainingInstall"
        :available="engine.canInstall"
        :busy="busy || progress"
        :choice="draft.trainingBackend || 'auto'"
        :options="engine.trainingFlavors || []"
        @install="perform('install')"
        @repair="perform('repair')"
      />
      <div class="between">
        <div class="row">
          <button v-if="!active" class="secondary" :disabled="!changed || busy" @click="perform('save')">
            保存配置
          </button>
          <button class="primary" :disabled="busy || progress" @click="perform('start')">
            <RefreshCw v-if="active" :size="14" />
            {{ active ? '应用并重启' : '保存并连接' }}
          </button>
        </div>
      </div>
    </section>
    <ServerTraining v-if="browserMode && !remote && engine.canManageTraining" />
    <section class="stack management">
      <h2>推理引擎</h2>
      <Engines v-if="running && route.page === 'runtime'" :key="engine.base" />
      <div v-else-if="!active" class="panel stack">
        <h3>llama.cpp</h3>
        <label>
          llama.cpp 自定义目录
          <input v-model.trim="draft.llamaDir" placeholder="自动查找 llama-server" />
        </label>
        <div class="row">
          <button
            class="secondary"
            @click="
              pick('directory', '选择 llama.cpp 目录').then((dir) => {
                if (dir) draft.llamaDir = dir
              })
            "
          >
            选择目录
          </button>
          <button @click="draft.llamaDir = ''">清空</button>
          <button class="secondary" :disabled="!changed || busy" @click="perform('save')">保存配置</button>
          <button
            v-if="engine.canInstallLlama && !draft.llamaDir"
            class="secondary"
            @click="perform('llama')"
            :disabled="busy || progress"
          >
            安装独立引擎
          </button>
        </div>
        <p class="engine-path">
          {{ engine.llamaDir || '未发现 llama-server' }} · 启动本机网关后可管理全部推理引擎。
        </p>
      </div>
      <p v-else class="panel muted">连接所选服务后即可管理推理引擎。</p>
    </section>
    <div class="panel logs">
      <div class="between">
        <h2>运行日志</h2>
        <div class="row">
          <button class="icon" title="复制日志" :disabled="!logs.length" @click="copy(logs.join('\n'))">
            <Clipboard :size="15" />
          </button>
          <button
            class="icon"
            title="导出日志"
            :disabled="!logs.length"
            @click="saveText('bqtrain.log', logs.join('\n'))"
          >
            <Download :size="15" />
          </button>
        </div>
      </div>
      <pre ref="logBox">{{ logs.join('\n') || '当前没有本地进程日志' }}</pre>
    </div>
  </div>
</template>
<style scoped>
.service {
  margin-top: 16px;
  padding-top: 14px;
  border-top: 1px solid var(--line);
}
.runtime {
  max-width: 960px;
}
.management,
.runtime > .panel {
  margin-bottom: 16px;
}
.runtime p,
.detail {
  font-size: 12.5px;
  color: var(--muted);
  margin-top: 5px;
}
.engine-head,
.check,
.switch {
  display: flex;
  align-items: center;
  gap: 9px;
}
.engine-icon {
  width: 44px;
  height: 44px;
  background: var(--tint);
  border-radius: 13px;
  color: var(--accent);
  display: grid;
  place-items: center;
  margin-right: 5px;
}
.grow {
  flex: 1;
  min-width: 0;
}
.switch {
  background: var(--soft);
  border-radius: 10px;
  padding: 3px;
  gap: 2px;
}
.switch button {
  font-size: 13px;
  color: var(--muted);
  padding: 6px 13px;
}
.switch button.on {
  color: var(--text);
  background: var(--surface);
  box-shadow: 0 1px 3px #0001;
}
.runtime label:not(.check) {
  display: grid;
  gap: 7px;
  font-size: 13px;
}
.check {
  cursor: pointer;
  font-size: 13px;
}
.engine-path {
  overflow-wrap: anywhere;
}
.runtime .warn {
  color: var(--danger);
  margin-top: 14px;
  word-break: break-word;
}
.logs pre {
  overflow: auto;
  white-space: pre-wrap;
  word-break: break-word;
  background: var(--soft);
  padding: 14px 16px;
  border-radius: 9px;
  max-height: 280px;
  margin: 10px 0 0;
  font-size: 12px;
}
</style>
