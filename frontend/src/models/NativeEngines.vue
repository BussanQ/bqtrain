<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { Box, Copy, Cpu, Layers, Waves, Server } from 'lucide-vue-next'
import {
  api,
  alertError,
  copy,
  desktop,
  engine,
  external,
  navigate,
  notify,
  refreshState,
  route,
  startStudio,
  studioStarting,
} from '../api'
import { errorText } from './catalog'
import { localOwner, nativeInference, trackEngineWrite } from './engineChoice'

defineProps<{
  llama?: { source?: string; installed_tag?: string; supported: boolean; job: { state: string } }
  backend?: string
  checking: boolean
  problem: string
  expanded: boolean
}>()
const emit = defineEmits<{ changed: []; configure: []; install: []; studio: [] }>()
interface Runtime {
  splash_auto: boolean
  splash: string
  splash_path?: string
  splash_source?: string
  splash_reason?: string
  splash_version?: string
  python: string
  reason?: string
  version?: string
}
const endpoint = '/api/settings/native-runtime'
const preference = '/api/settings/default-engine'
const selected = ref('')
const saving = ref(false)
const failure = ref('')
const runtime = ref<Runtime>()
const checkingRuntime = ref('')
const runtimeError = ref('')
const editor = ref('')
const python = ref('')
const path = ref('')
const automatic = ref(true)
function edit(kind: string) {
  if (editor.value === kind) {
    editor.value = ''
    return
  }
  editor.value = kind
  python.value = runtime.value?.python || ''
  path.value = runtime.value?.splash || ''
  automatic.value = runtime.value?.splash_auto ?? true
}
async function saveRuntime() {
  if (!runtime.value || checkingRuntime.value || !localOwner()) return
  const mlx = editor.value === 'mlx'
  checkingRuntime.value = editor.value
  runtimeError.value = ''
  try {
    const body = mlx
      ? { python: python.value.trim() }
      : { splash_auto: automatic.value, splash: path.value.trim() }
    const result = await trackEngineWrite(api<Runtime>(endpoint, body, 'PATCH'))
    if (!mlx && result.python === runtime.value.python) result.version = runtime.value.version
    runtime.value = result
    editor.value = ''
    notify(mlx ? 'MLX 路径已保存，请检测环境。' : 'Splash 配置已保存。')
  } catch (e) {
    runtimeError.value = errorText(e)
  } finally {
    checkingRuntime.value = ''
  }
}
const guide = ref(false)
const command = 'brew install incoai/tap/splash'
const stopping = ref(false)
const changing = computed(
  () => stopping.value || studioStarting.value || engine.value?.studioStarting || engine.value?.studioStopping
)
const splashState = computed(() => {
  const status = runtime.value
  if (checkingRuntime.value === 'splash' || checkingRuntime.value === 'all') return '检测中'
  if (!status) return '检测失败'
  if (status.splash_version) return '可用'
  if (status.splash_source === '已禁用') return '已禁用'
  if (status.splash_reason?.includes('未发现')) return '未发现'
  if (status.splash_reason?.includes('不兼容')) return '不兼容'
  return '不可用'
})
async function updateDefault(event?: Event) {
  if (!localOwner() || saving.value) return
  saving.value = true
  failure.value = ''
  try {
    const choice = (event?.target as HTMLSelectElement | undefined)?.value
    const result = choice
      ? await trackEngineWrite(api<{ engine: string }>(preference, { engine: choice }, 'PUT'))
      : await api<{ engine: string }>(preference)
    selected.value = result.engine
    if (choice) {
      emit('changed')
      notify('默认推理引擎已保存，驻留模型保持不变。')
    }
  } catch (e) {
    failure.value = errorText(e)
    if (event) (event.target as HTMLSelectElement).value = selected.value
  } finally {
    saving.value = false
  }
}
async function detect(kind: 'all' | 'mlx' | 'splash') {
  if (!localOwner() || checkingRuntime.value) return
  checkingRuntime.value = kind
  runtimeError.value = ''
  try {
    if (kind === 'mlx') {
      const result = await api<Runtime>(endpoint, { action: 'probe' })
      if (runtime.value) Object.assign(runtime.value, { version: result.version, reason: result.reason })
    } else {
      const result = await api<Runtime>(endpoint)
      if (kind === 'splash' && result.python === runtime.value?.python) result.version = runtime.value?.version
      runtime.value = result
    }
  } catch (e) {
    runtimeError.value = errorText(e)
    if (kind === 'mlx' && runtime.value) {
      Object.assign(runtime.value, { version: undefined, reason: runtimeError.value })
      runtimeError.value = ''
    } else runtime.value = undefined
  } finally {
    checkingRuntime.value = ''
  }
}
async function stopStudio() {
  if (!localOwner() || changing.value) return
  stopping.value = true
  try {
    await desktop().StopStudio()
  } catch (e) {
    alertError(e)
  } finally {
    stopping.value = false
    await refreshState()
  }
}
function refresh() {
  void updateDefault()
  void detect('all')
}
onMounted(() => {
  if (localOwner()) refresh()
})
</script>

<template>
  <template v-if="!localOwner()">
    <p class="note">当前仅管理所连接的 Studio 服务，本机默认引擎与运行环境不受影响。</p>
    <slot />
  </template>
  <section v-else class="panel overview">
    <div class="wrap-row heading">
      <div class="push">
        <h2>默认推理引擎</h2>
        <p class="hint">本次指定优先，其次为模型偏好。默认引擎不适配时按模型格式选择。</p>
      </div>
      <select aria-label="默认推理引擎" :value="selected" :disabled="saving || !selected" @change="updateDefault">
        <option v-if="!selected" disabled value="">{{ failure ? '读取失败' : '读取中…' }}</option>
        <option value="auto">自动选择</option>
        <option value="llama.cpp">llama.cpp</option>
        <option value="mlx-lm">MLX（mlx-lm）</option>
        <option value="splash">Splash</option>
      </select>
    </div>
    <div v-if="failure" class="error-box">
      {{ failure }}
      <button class="link" @click="updateDefault()">重试</button>
    </div>
    <p v-if="!nativeInference()" class="note">Studio 兼容模式正在接管推理。本机默认仅在独立推理时使用。</p>
    <div class="item">
      <span class="mark"><Cpu :size="17" /></span>
      <div>
        <div class="wrap-row">
          <h3>llama.cpp</h3>
          <span class="pill" :class="{ positive: llama?.installed_tag && !problem && !checking }">
            {{
              checking
                ? '检测中'
                : problem
                  ? '检测失败'
                  : llama?.job.state === 'running'
                    ? '安装中'
                    : llama?.installed_tag
                      ? '已安装'
                      : '未安装'
            }}
          </span>
        </div>
        <p class="hint">GGUF · {{ backend || '默认后端' }} {{ llama?.installed_tag }}</p>
      </div>
      <div class="wrap-row">
        <button
          v-if="llama?.supported && (!llama.installed_tag || ['system','shared'].includes(llama.source || '')) && !problem"
          class="secondary"
          :disabled="checking || llama.job.state === 'running'"
          @click="emit('install')"
        >
          安装独立引擎
        </button>
        <button class="secondary" :aria-expanded="expanded" @click="emit('configure')">
          {{ expanded ? '收起管理' : '路径与更新' }}
        </button>
      </div>
    </div>
    <slot />
    <div class="item">
      <span class="mark"><Layers :size="17" /></span>
      <div>
        <div class="wrap-row">
          <h3>MLX</h3>
          <span class="pill" :class="{ positive: runtime?.version && !checkingRuntime }">
            {{
              ['all', 'mlx'].includes(checkingRuntime)
                ? '检测中'
                : !runtime
                  ? '检测失败'
                  : runtime.reason
                    ? '不可用'
                    : runtime.version
                      ? '可用'
                      : '待检测'
            }}
          </span>
        </div>
        <p class="hint" :title="runtime?.python">
          mlx-lm {{ runtime?.version }} · {{ runtime?.reason || runtime?.python || '独立 Python 环境' }}
        </p>
      </div>
      <div class="wrap-row">
        <button class="secondary" :disabled="!!checkingRuntime" @click="detect(runtime ? 'mlx' : 'all')">
          检测 MLX
        </button>
        <button class="secondary" :disabled="!runtime || !!checkingRuntime" @click="edit('mlx')">
          配置 Python
        </button>
      </div>
    </div>
    <form v-if="editor === 'mlx'" class="guide stack" @submit.prevent="saveRuntime">
      <label class="field">
        独立 MLX Python
        <input v-model="python" placeholder="/绝对路径/venv/bin/python" spellcheck="false" />
      </label>
      <p class="hint">请选择已安装 mlx-lm 的可信 Python 环境。仅支持 Apple Silicon，留空恢复自动查找。</p>
      <div class="wrap-row">
        <button class="primary" :disabled="!!checkingRuntime">保存 MLX 配置</button>
        <button type="button" @click="editor = ''">取消</button>
      </div>
    </form>
    <div class="item">
      <span class="mark"><Waves :size="17" /></span>
      <div>
        <div class="wrap-row">
          <h3>Splash</h3>
          <span class="pill" :class="{ positive: splashState === '可用' }">{{ splashState }}</span>
        </div>
        <p class="hint" :title="runtime?.splash_path">
          DFlash2 ·
          {{
            runtime?.splash_reason ||
            (runtime?.splash_version ? runtime.splash_version + ' · ' + runtime.splash_source : '本机 CLI')
          }}
        </p>
      </div>
      <div class="wrap-row">
        <button class="link" :aria-expanded="guide" @click="guide = !guide">安装引导</button>
        <button class="secondary" :disabled="!!checkingRuntime" @click="detect('splash')">重新检测</button>
        <button class="secondary" :disabled="!runtime || !!checkingRuntime" @click="edit('splash')">
          配置路径
        </button>
      </div>
    </div>
    <form v-if="editor === 'splash'" class="guide stack" @submit.prevent="saveRuntime">
      <label class="field">
        独立 Splash CLI
        <input
          v-model="path"
          @input="automatic = false"
          placeholder="/opt/homebrew/bin/splash"
          spellcheck="false"
        />
      </label>
      <label class="check">
        <input type="checkbox" v-model="automatic" />
        自动发现 Splash
      </label>
      <p class="hint">仅指定可信的 splash 绝对路径。关闭自动发现并留空即可禁用。</p>
      <div class="wrap-row">
        <button class="primary" :disabled="!!checkingRuntime">保存 Splash 配置</button>
        <button type="button" @click="editor = ''">取消</button>
      </div>
    </form>
    <div v-if="guide" class="guide stack">
      <div class="row">
        <Box :size="16" />
        <b>官方 Splash 安装引导</b>
      </div>
      <p class="hint">需要 Apple M3 或更新芯片、macOS 26.4+ 和 Homebrew。请在终端自行执行，应用只复制命令。</p>
      <div class="wrap-row">
        <code class="push">{{ command }}</code>
        <button class="secondary" @click="copy(command)">
          <Copy :size="14" />
          复制命令
        </button>
      </div>
      <p class="hint">
        安装后执行
        <code>splash --version</code>
        ，确认版本为 1.9.1 或更新的 1.x，再点「重新检测」。如已禁用，请在「配置路径」开启自动发现或指定可信的
        splash 绝对路径。
      </p>
      <button class="link" @click="external('https://github.com/incoai/splash#installation').catch(alertError)">
        查看官方安装说明 ↗
      </button>
    </div>
    <div v-if="runtimeError" class="error-box">
      {{ runtimeError }}
      <button class="link" @click="detect('all')">重试</button>
    </div>
    <div class="item">
      <span class="mark"><Server :size="17" /></span>
      <div>
        <div class="wrap-row">
          <h3>Studio</h3>
          <span class="pill" :class="{ positive: engine?.pid && !changing }">
            {{ changing ? '切换中' : engine?.pid ? '运行中' : engine?.python ? '未启动' : '未配置' }}
          </span>
        </div>
        <p class="hint" :title="engine?.python">
          Python · {{ engine?.pid ? 'PID ' + engine.pid : engine?.python || '请先选择或安装解释器' }}
        </p>
      </div>
      <div class="wrap-row">
        <button v-if="engine?.pid" class="secondary" :disabled="changing" @click="stopStudio">停止 Studio</button>
        <button v-else-if="engine?.python" class="secondary" :disabled="changing" @click="startStudio">
          启动 Studio
        </button>
        <button
          class="secondary"
          @click="route.page === 'runtime' ? emit('studio') : navigate('runtime', { focus: 'studio' })"
        >
          配置 Studio
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.overview {
  container-type: inline-size;
  overflow-wrap: anywhere;
}
.heading {
  padding-bottom: 14px;
}
.heading select {
  width: 170px;
}
.item {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: 12px;
  align-items: center;
  padding: 13px 0;
  border-top: var(--cat-line);
}
.item:last-child {
  padding-bottom: 0;
}
.item .hint {
  margin: 3px 0 0;
}
.item h3 {
  font-size: 14px;
}
.guide {
  background: var(--soft);
  padding: 14px;
  border-radius: 10px;
  margin-bottom: 12px;
}
.guide code {
  user-select: text;
  font-size: 12px;
}
@container (max-width: 520px) {
  .item {
    grid-template-columns: auto minmax(0, 1fr);
    gap: 6px 10px;
  }
  .item > :last-child {
    grid-column: 2;
  }
  .heading .push {
    flex-basis: 100%;
  }
}
</style>
