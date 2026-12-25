<script setup lang="ts">
import { computed, onActivated, onDeactivated, onMounted, onUnmounted, ref, watch } from 'vue'
import {
  CheckCircle2,
  Clipboard,
  Download,
  ExternalLink,
  Eye,
  EyeOff,
  FolderOpen,
  Loader2,
  Play,
  RefreshCw,
  Square,
  Terminal,
  Server,
  Laptop,
  ChevronRight,
} from 'lucide-vue-next'
import {
  alertError,
  confirmAction,
  copy,
  desktop,
  engine,
  external,
  navigate,
  notify,
  pick,
  refreshState,
  route,
  saveText,
  startStudio,
  studioStarting,
  type Config,
} from '../api'

const draft = ref<Config>({ autoStart: true, tools: true, python: '', remote: '', port: 0, shareHub: false })
const remote = ref(false),
  busy = ref(false),
  logs = ref<string[]>([]),
  password = ref(''),
  user = ref('unsloth'),
  visible = ref(false)
const replacement = ref(''),
  repeat = ref('')
const phase = computed(() => engine.value?.phase)
const running = computed(() => phase.value === 'running')
const active = computed(() => ['running', 'starting', 'installing', 'login'].includes(phase.value || ''))
const progress = computed(() => ['starting', 'installing', 'stopping'].includes(phase.value || ''))
const desc = computed(
  () =>
    ({
      starting: '正在启动',
      installing: '正在安装依赖',
      stopping: '正在停止',
      error: '启动失败',
      login: '需要登录',
      running: '运行中',
      stopped: '服务已停止',
    })[phase.value || 'stopped']
)
const logBox = ref<HTMLElement>()
const config = computed<Config>(() => ({ ...draft.value, remote: remote.value ? draft.value.remote.trim() : '' }))
const changed = computed(() => JSON.stringify(config.value) !== JSON.stringify(engine.value?.config))
const noRuntime = computed(() => !remote.value && !engine.value?.python && !draft.value.python)
watch(
  () => JSON.stringify(engine.value?.config),
  () => {
    if (engine.value) {
      draft.value = { ...engine.value.config }
      remote.value = !!draft.value.remote
    }
  },
  { immediate: true }
)
let interval = 0
async function read() {
  if (!window.go) return
  const data = await desktop().Logs()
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
async function stopStudio() {
  busy.value = true
  try {
    await desktop().StopStudio()
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
    await refreshState()
  }
}
async function perform(action: 'start' | 'stop' | 'install' | 'llama' | 'save' | 'login') {
  if (busy.value) return
  busy.value = true
  try {
    const go = desktop()
    if (action === 'login') {
      if (engine.value?.passwordRequired) {
        if (!replacement.value || replacement.value !== repeat.value) throw new Error('两次输入的新密码不一致')
        await go.ChangePassword(password.value, replacement.value)
      } else await go.Login(user.value, password.value)
      replacement.value = repeat.value = password.value = ''
      return
    }
    const install = action === 'install' || action === 'llama'
    const planned = { ...config.value }
    if (action === 'install') planned.python = ''
    if (action === 'llama') planned.llamaDir = ''
    if (action === 'start' || action === 'save' || install) {
      if (remote.value && !config.value.remote) throw new Error('请填写远程服务地址')
      if (!Number.isInteger(config.value.port)) throw new Error('请填写整数端口，填 0 自动分配')
      await go.ValidateConfig(planned)
    }
    if (install) {
      const engineOnly = action === 'llama'
      const body = engineOnly
        ? '从 llama.cpp 官方仓库下载并校验适合本机的版本。完成后将切换到 BQTrain 专用目录中的引擎，保留原来的安装。'
        : '使用 uv 在 BQTrain 专用目录下载并安装独立的 Studio 及训练依赖，可能占用数 GB 磁盘。原有 Python 环境不会被删除。'
      if (
        !(await confirmAction(
          body + ' 安装成功后会应用当前本机配置并启动服务。',
          engineOnly ? '安装独立 llama.cpp？' : '安装独立运行时？'
        ))
      )
        return
    }
    if (active.value) {
      if (
        !(await confirmAction(
          phase.value === 'installing'
            ? '将取消本次组件安装并移除未完成的下载。'
            : engine.value?.config.remote
              ? '将断开当前远程连接。'
              : '应用新配置将重启本地服务，中断未完成的训练、推理、下载及定时任务。',
          phase.value === 'installing' ? '取消安装？' : '停止当前服务？'
        ))
      )
        return
      await go.Stop()
    }
    if (action === 'stop') return
    if (install) {
      await go.Install(action === 'llama' ? 'llama' : 'studio', planned)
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
  const p = await pick('file', '选择安装了 Studio 的 Python 解释器')
  if (p) draft.value.python = p
}
</script>
<template>
  <div class="page runtime" v-if="engine">
    <div class="page-head">
      <div>
        <h1>运行环境</h1>
        <p class="muted">本机网关随应用启动，GGUF 和 MLX 可独立运行。训练等功能需单独启动 Python Studio。</p>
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
            {{ engine.config.remote ? '远程 Studio' : '本机 Go 网关' }} ·
            {{ desc }}
          </h2>
          <div class="row detail">
            <span class="truncate">{{ engine.config.remote ? engine.origin : engine.home }}</span>
          </div>
        </div>
        <button v-if="running && route.page === 'runtime'" @click="navigate('chat')">
          进入对话
          <ChevronRight :size="15" />
        </button>
        <button class="secondary" v-if="active && (engine.config.remote || phase === 'installing')" :disabled="busy" @click="perform('stop')">
          <Square :size="14" />
          {{ phase === 'installing' ? '取消安装' : engine.config.remote ? '断开' : '停止' }}
        </button>
        <button v-if="!active" class="primary" :disabled="busy || progress" @click="perform('start')">
          <Play :size="15" />
          {{ remote ? '连接' : '启动服务' }}
        </button>
      </div>
      <template v-if="running && !engine.config.remote">
        <div class="between service">
          <div>
            <h2>本机推理 · {{ engine.modelLoading ? '加载中' : engine.modelCount ? '运行中' : '未加载模型' }}</h2>
            <p>{{ engine.modelCount || 0 }} 个原生模型驻留，加载时启动，卸载时停止。</p>
          </div>
          <button v-if="!engine.ownerLocked && (!engine.pid || engine.managedLogin)" class="secondary" @click="navigate('settings', { tab: 'inference' })">推理与资源</button>
          <button class="secondary" @click="navigate('models')">管理模型</button>
        </div>
        <div class="between service">
          <div>
            <h2>Python Studio · {{ engine.studioStopping ? '停止中' : engine.studioStarting || studioStarting ? '启动中' : engine.studioLogin ? '等待登录' : engine.pid ? '运行中' : engine.python ? '已停止' : '未检测到解释器' }}</h2>
            <p v-if="engine.pid">PID {{ engine.pid }} · {{ engine.origin }}</p>
            <p v-else>启动后可训练、导出和使用 Studio 专属工具，等待 Studio 的任务也可能开始。</p>
          </div>
          <button v-if="engine.pid" class="secondary" :disabled="busy || engine.studioStopping" @click="stopStudio">停止 Studio</button>
          <button v-else-if="engine.python" class="secondary" :disabled="busy || studioStarting || engine.studioStarting" @click="startStudio">启动 Studio</button>
        </div>
      </template>
      <p class="warn" v-if="engine.error">{{ engine.error }}</p>
      <div v-if="phase === 'login' || engine.studioLogin" class="login">
        <p class="muted">{{ engine.studioLogin ? '登录后可使用 Studio 功能。已有的原生推理会话可继续使用。' : '使用该 Studio 的账号登录。远程密码仅用于本次连接。' }}</p>
        <form v-if="engine.passwordRequired" class="stack" @submit.prevent="perform('login')">
          <p>首次登录请设置新密码。</p>
          <input
            v-model="password"
            type="password"
            placeholder="初始密码或设置代码"
            autocomplete="current-password"
            required
          />
          <input v-model="replacement" type="password" placeholder="新密码" autocomplete="new-password" required />
          <input v-model="repeat" type="password" placeholder="确认新密码" autocomplete="new-password" required />
          <button class="primary" :disabled="busy">设置密码并登录</button>
        </form>
        <form v-else @submit.prevent="perform('login')" class="row">
          <input v-model.trim="user" placeholder="用户名" autocomplete="username" required />
          <input
            v-model="password"
            autocomplete="current-password"
            :type="visible ? 'text' : 'password'"
            placeholder="密码"
            required
          />
          <button type="button" class="icon" @click="visible = !visible">
            <EyeOff v-if="visible" :size="16" />
            <Eye v-else :size="16" />
          </button>
          <button class="primary" :disabled="busy">登录</button>
        </form>
      </div>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>连接方式</h2>
        <div class="switch">
          <button :class="{ on: !remote }" @click="remote = false">
            <Laptop :size="15" />
            本机
          </button>
          <button :class="{ on: remote }" @click="remote = true">
            <Server :size="15" />
            远程
          </button>
        </div>
      </div>
      <template v-if="!remote">
        <label>
          Python 解释器
          <span class="row">
            <input
              v-model="draft.python"
              :placeholder="engine.python ? '自动识别 · ' + engine.python : '选择包含 studio.backend 的解释器'"
              list="py-list"
            />
            <button class="secondary" @click.prevent="browse">
              <FolderOpen :size="15" />
              选择
            </button>
          </span>
        </label>
        <datalist id="py-list"><option v-for="p in engine.candidates" :value="p" :key="p" /></datalist>
        <div class="between">
          <div>
            <h3>服务端口</h3>
            <p>只监听 127.0.0.1，填 0 让系统自动分配端口。</p>
          </div>
          <input v-model.number="draft.port" type="number" min="0" max="65535" style="width: 112px" />
        </div>
        <label class="check">
          <input v-model="draft.tools" type="checkbox" />
          允许聊天和定时任务使用工具（代码沙盒需要 Studio）
        </label>
        <div>
          <label class="check">
            <input v-model="draft.shareHub" type="checkbox" />
            使用系统 Hugging Face 模型缓存
          </label>
          <p>默认将新下载写入独立缓存。模型库也会列出在其他位置发现的已有权重。开启后，新下载也会写入共享缓存。</p>
        </div>
        <details>
          <summary>模型缓存、嵌入后端与 llama.cpp 路径</summary>
          <label class="check">
            <input type="checkbox" v-model="draft.studioInference" />
            Studio 运行时使用其推理与模型库（支持 Xet 和专用模型）
          </label>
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
            <label>
              llama.cpp 目录
              <span class="row">
                <input v-model.trim="draft.llamaDir" placeholder="自动查找 llama-server" />
                <button
                  class="secondary"
                  @click.prevent="
                    pick('directory', '选择 llama.cpp 目录').then((x) => {
                      if (x) draft.llamaDir = x
                    })
                  "
                >
                  选择
                </button>
              </span>
            </label>
            <label>
              知识库嵌入后端
              <select v-model="draft.embedBackend">
                <option value="">跟随运行时</option>
                <option value="auto">自动选择</option>
                <option value="sentence-transformers">Sentence Transformers · 本地 safetensors</option>
                <option value="llama-server">llama-server · GGUF</option>
              </select>
            </label>
            <p>留空使用默认目录。更改后请应用并重启，已有文件需要自行迁移。</p>
          </div>
        </details>
        <div class="install between">
          <div>
            <h3>{{ noRuntime ? '未检测到 Studio Python' : '独立安装' }}</h3>
            <p>
              {{
                engine.canInstall
                  ? '使用 uv 安装独立 Python 环境与 Unsloth Studio 依赖。'
                  : '安装 uv 后可在此创建独立环境，也可直接选择现有解释器。'
              }}
            </p>
          </div>
          <button
            v-if="engine.canInstall"
            class="secondary"
            @click="perform('install')"
            :disabled="busy || progress"
          >
            <Download :size="15" />
            安装运行时
          </button>
          <button
            v-else
            class="secondary"
            @click="external('https://docs.astral.sh/uv/getting-started/installation/')"
          >
            获取 uv
            <ExternalLink :size="15" />
          </button>
        </div>
        <div class="install between">
          <div class="grow">
            <h3>
              GGUF 推理引擎 ·
              {{
                engine.llamaSource === 'private'
                  ? '独立安装'
                  : ['shared', 'system'].includes(engine.llamaSource)
                    ? '复用已有引擎'
                    : engine.llamaSource === 'selected'
                      ? '指定目录'
                      : '未指定'
              }}
            </h3>
            <p v-if="engine.llamaDir" class="engine-path">{{ engine.llamaDir }}</p>
            <p v-if="['shared', 'system'].includes(engine.llamaSource) || engine.llamaSource === 'selected'">
              本地更新仅安装到专用目录，保留现有引擎。
            </p>
            <p v-else-if="!engine.llamaSource">可直接安装或在上方指定已有 llama.cpp 目录。GGUF 无需 Python。</p>
            <p v-if="!engine.llamaSource && engine.canInstallLlama === false" class="warn">
              专用目录已存在且没有找到可执行文件，请检查数据目录下的 llama.cpp。
            </p>
          </div>
          <button
            v-if="engine.canInstallLlama"
            class="secondary"
            @click="perform('llama')"
            :disabled="busy || progress"
          >
            <Download :size="15" />
            安装独立引擎
          </button>
          <button
            v-else-if="running && !engine.config.remote && engine.llamaSource"
            class="secondary"
            @click="navigate('models', { tab: 'engines' })"
          >
            管理引擎
          </button>
        </div>
      </template>
      <label v-else>
        Studio 服务地址
        <input type="url" placeholder="https://studio.example.com" v-model="draft.remote" />
        <p>使用已配置登录密码的 Studio 服务根地址。远程连接要求 HTTPS，本机也可使用 HTTP。</p>
      </label>
      <div class="between">
        <label v-if="remote" class="check">
          <input type="checkbox" v-model="draft.autoStart" />
          启动 BQTrain 时自动连接远程 Studio
        </label>
        <span v-else class="hint">本机 Go 网关随应用启动，Studio 手动启动。</span>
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
.service { margin-top: 16px; padding-top: 14px; border-top: 1px solid var(--line); }
.runtime {
  max-width: 960px;
}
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
.install {
  background: var(--soft);
  border-radius: 10px;
  padding: 13px 15px;
}
.runtime .warn {
  color: var(--danger);
  margin-top: 14px;
  word-break: break-word;
}
.login {
  margin-top: 14px;
  border-top: 1px solid var(--border);
  padding-top: 14px;
}
.login form {
  margin-top: 10px;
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
