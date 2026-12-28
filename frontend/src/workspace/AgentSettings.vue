<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, ref, watch } from 'vue'
import { Copy, ExternalLink, RefreshCw, TerminalSquare } from 'lucide-vue-next'
import { alertError, api, confirmAction, copy, external, navigate, notify } from '../api'
import { browserMode } from '../web'
import { errorText, lines, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
import DesktopGateway from './DesktopGateway.vue'

type Client = { id: string; name: string; docs: string; command: string; protocol: string; delegate: boolean }
type AgentInfo = {
  clients: Client[]
  installed: Record<string, string>
  models: {
    id: string
    model: string
    repo: string
    loaded: boolean
    tools: boolean
    context: number
    pid: number
  }[]
  files: { name: string; path: string; format: string; variant: string; bytes: number }[]
  server: string
  platform: string
  binary: string
}
const path = '/api/settings/agent-clients'
const info = ref<AgentInfo>()
const mode = ref<'current' | 'local' | 'remote'>('current')
const agent = ref('claude')
const shell = ref('posix')
const engine = ref('')
const endpoint = ref('')
const serverModel = ref('')
const local = ref('')
const target = ref('')
const filter = ref('')
const variant = ref('')
const quantize = ref(false)
const parallel = ref(false)
const persist = ref(false)
const preview = ref(false)
const delegate = ref(false)
const context = ref<number>()
const maxTokens = ref<number>()
const reasoning = ref('')
const effort = ref('')
const extras = ref('')
const generated = ref<any>()
const previewError = ref('')
const secret = ref('')
const { busy, perform } = useAction()
const { loading, reload, error } = useLoad(async () => {
  const v = await api<AgentInfo>(path)
  if (!info.value) {
    shell.value = v.platform === 'windows' ? 'powershell' : 'posix'
  }
  info.value = v
  if (!v.models.some((m) => m.model === target.value)) target.value = v.models[0]?.model || ''
})
const clients = computed(() => info.value?.clients || [])
const selected = computed(() => clients.value.find((x) => x.id === agent.value))
const loaded = computed(() => info.value?.models.find((x) => x.model === target.value))
const residentURL = computed(() => (browserMode ? location.origin + '/v1' : info.value?.server || ''))
const localFile = computed(() => info.value?.files.find((x) => x.path === local.value))
const files = computed(
  () =>
    info.value?.files
      .filter((x) => (x.name + ' ' + x.variant + ' ' + x.path).toLowerCase().includes(filter.value.toLowerCase()))
      .slice(0, 180) || []
)
const model = computed(() =>
  mode.value === 'current' ? target.value : mode.value === 'local' ? local.value.trim() : serverModel.value.trim()
)
const server = computed(() =>
  mode.value === 'remote' ? endpoint.value.trim() : mode.value === 'current' ? residentURL.value : ''
)
const variants = computed(() =>
  localFile.value?.format === 'gguf'
    ? info.value?.files.filter((x) => x.format === 'gguf' && x.name === localFile.value?.name)
    : []
)
watch(local, () => {
  const file = localFile.value
  if (file) variant.value = file.variant || ''
  else variant.value = ''
})
watch(agent, () => {
  if (!selected.value?.delegate) delegate.value = false
})
const options = computed(() => ({
  agent: agent.value,
  model: model.value,
  server: server.value,
  shell: shell.value,
  engine: mode.value === 'local' ? engine.value : '',
  variant: mode.value === 'local' && (!engine.value || engine.value === 'llama.cpp') ? variant.value.trim() : '',
  tensor_parallel: mode.value === 'local' && parallel.value && ['', 'llama.cpp'].includes(engine.value),
  quantize: mode.value === 'local' && quantize.value && ['mlx-lm', 'transformers'].includes(engine.value),
  context: context.value || 0,
  max_tokens: maxTokens.value || 0,
  reasoning: reasoning.value,
  effort: effort.value,
  serve: mode.value === 'local',
  persist: persist.value,
  subagent: delegate.value,
  preview: preview.value,
  args: lines(extras.value),
}))
let seq = 0,
  timer = 0
watch(
  options,
  (opt) => {
    const ticket = ++seq
    clearTimeout(timer)
    generated.value = undefined
    previewError.value = ''
    if (mode.value !== 'local' && !opt.server) return
    if (mode.value === 'local' && !opt.model) return
    timer = window.setTimeout(async () => {
      try {
        const value = await api(path, opt)
        if (ticket === seq) generated.value = value
      } catch (e) {
        if (ticket === seq) previewError.value = errorText(e)
      }
    }, 170)
  },
  { immediate: true }
)
onBeforeUnmount(() => {
  clearTimeout(timer)
  seq++
  secret.value = ''
})
onDeactivated(() => {
  secret.value = ''
})
async function issue() {
  const m = loaded.value
  if (!m || mode.value !== 'current') return
  void perform(async () => {
    if (!(await confirmAction('为 ' + m.model + ' 创建有效期 30 天的推理密钥？可在 API 密钥设置中随时撤销。')))
      return
    const result = await api('/api/auth/api-keys', {
      name: 'BQTrain · ' + selected.value?.name,
      access: 'inference',
      models: [m.id],
      expires_in_days: 30,
    })
    secret.value = result.key
  })
}
function startEndpoint() {
  void perform(async () => {
    if (
      !(await confirmAction('仅在本机回环地址启用推理接口，允许客户端使用获准的模型。可在推理与资源设置中关闭。'))
    )
      return
    await api('/api/settings/native-runtime', { action: 'enable', port: 0, authorize: true })
    await reload()
    notify('本机推理接口已启用')
  })
}
const usage = computed(() =>
  agent.value === 'opencode'
    ? '@bqtrain 请分析这段代码并给出建议。'
    : '请用 BQTrain 的 ask_local_model 工具解释选中的函数，先让我确认要发送的代码。'
)
</script>

<template>
  <div class="stack">
    <section class="panel stack">
      <div class="between">
        <h2 class="row">
          <TerminalSquare :size="18" />
          编程助手
        </h2>
        <button title="重新检测客户端" :disabled="loading" @click="reload">
          <RefreshCw :size="15" :class="{ spin: loading }" />
        </button>
      </div>
      <p class="hint">选择客户端和模型，复制命令到终端执行。网页和桌面不会启动外部助手。</p>
      <p class="failure" v-if="error">{{ error }}</p>
      <div class="clients">
        <button
          type="button"
          v-for="c of clients"
          :key="c.id"
          :aria-pressed="agent === c.id"
          @click="agent = c.id"
          :title="info?.installed[c.id] || 'PATH 中未检测到 ' + c.command"
        >
          <span class="row">
            <i :class="{ found: info?.installed[c.id] }" />
            <b>{{ c.name }}</b>
          </span>
          <small>{{ c.protocol }}</small>
        </button>
      </div>
      <div class="between" v-if="selected">
        <span class="hint truncate">
          {{ info?.installed[selected.id] || 'PATH 中未检测到 ' + selected.command }}
        </span>
        <button class="link" @click="external(selected.docs).catch(alertError)">
          配置文档
          <ExternalLink :size="13" />
        </button>
      </div>
      <label v-if="selected?.delegate" class="check">
        <input type="checkbox" v-model="delegate" />
        保留主助手的模型，仅委派选定任务
      </label>
    </section>
    <section class="panel stack">
      <h2>模型与服务</h2>
      <div class="tabs-row">
        <button :class="{ active: mode === 'current' }" @click="mode = 'current'">当前工作区</button>
        <button :class="{ active: mode === 'local' }" @click="mode = 'local'">按需启动</button>
        <button :class="{ active: mode === 'remote' }" @click="mode = 'remote'">其他服务</button>
      </div>
      <template v-if="mode === 'current'">
        <p class="hint" v-if="residentURL">{{ residentURL }}</p>
        <button v-else class="secondary" :disabled="busy" @click="startEndpoint">启用本机推理接口</button>
        <label v-if="info?.models.length">
          已授权提供的模型
          <select v-model="target">
            <option v-for="m of info.models" :key="m.id" :value="m.model">
              {{ m.model }} · {{ m.loaded ? '已加载' : '自动加载' }} · {{ m.context }} tokens
            </option>
          </select>
        </label>
        <p v-else class="callout">
          请先在模型库加载模型。
          <button @click="navigate('models')">进入模型库</button>
        </p>
        <p v-if="loaded?.loaded && !loaded.tools" class="hint">
          此模型没有声明工具调用能力。部分编程助手可能只能使用文字问答。
        </p>
        <div class="row">
          <button v-if="loaded" :disabled="busy" class="secondary" @click="issue">为此模型创建密钥</button>
          <button @click="navigate('settings', { tab: 'keys' })">管理 API 密钥</button>
        </div>
      </template>
      <template v-else-if="mode === 'local'">
        <p class="hint">启动独立推理进程。退出客户端时释放模型。指定未缓存的仓库可能需要下载权重。</p>
        <input type="search" v-model="filter" placeholder="筛选本机模型和量化版本" />
        <select aria-label="选择本机模型" v-if="files.length" v-model="local">
          <option value="">手工填写路径或仓库</option>
          <option v-for="f in files" :value="f.path" :key="f.path">
            {{ f.name }} · {{ f.variant || f.format }}
          </option>
        </select>
        <label>
          模型路径或仓库 ID
          <input v-model="local" placeholder="绝对路径或组织名/仓库名" />
        </label>
        <div class="pair">
          <label>
            引擎
            <select v-model="engine">
              <option value="">自动选择</option>
              <option>llama.cpp</option>
              <option>mlx-lm</option>
              <option>mlx-vlm</option>
              <option>transformers</option>
            </select>
          </label>
          <label v-if="!engine || engine === 'llama.cpp'">
            GGUF 量化版本
            <select
              v-if="variants?.length"
              :value="local"
              @change="local = ($event.target as HTMLSelectElement).value"
            >
              <option v-for="v in variants" :value="v.path" :key="v.path">{{ v.variant || v.name }}</option>
            </select>
            <input v-else v-model="variant" placeholder="可选，如 Q4_K_M" />
          </label>
        </div>
        <label class="check" v-if="['mlx-lm', 'transformers'].includes(engine)">
          <input type="checkbox" v-model="quantize" />
          以 4 位加载未量化权重
        </label>
        <label class="check" v-if="!engine || engine === 'llama.cpp'">
          <input type="checkbox" v-model="parallel" />
          启用多 GPU 张量并行
        </label>
      </template>
      <template v-else>
        <label>
          推理接口地址
          <input type="url" v-model="endpoint" placeholder="https://train.example.org/v1" />
        </label>
        <label>
          模型 ID 或别名
          <input v-model="serverModel" placeholder="留空使用已加载的模型" />
        </label>
      </template>
      <p class="hint" v-if="mode !== 'local'">
        请先在终端通过环境变量
        <code>BQTRAIN_API_KEY</code>
        提供推理密钥。不要将密钥粘贴进参数或共享的命令。
      </p>
      <div class="pair">
        <label>
          上下文长度
          <input v-model.number="context" type="number" min="256" placeholder="模型默认值" />
        </label>
        <label>
          最大输出
          <input v-model.number="maxTokens" type="number" min="1" placeholder="客户端默认值" />
        </label>
        <label>
          思考模式
          <select v-model="reasoning">
            <option value="">模型默认</option>
            <option value="on">启用</option>
            <option value="off">停用</option>
          </select>
        </label>
        <label>
          推理强度
          <select v-model="effort">
            <option value="">模型默认</option>
            <option v-for="n in ['minimal', 'low', 'medium', 'high', 'xhigh']">{{ n }}</option>
          </select>
        </label>
      </div>
      <p class="hint">思考设置由模型模板决定。已有进程的上下文长度不能在这里扩大。</p>
    </section>
    <section class="panel stack">
      <div class="between">
        <h2>启动命令</h2>
        <select aria-label="终端" v-model="shell">
          <option value="posix">Bash / Zsh</option>
          <option value="powershell">PowerShell</option>
          <option value="cmd">Windows CMD</option>
        </select>
      </div>
      <label class="check">
        <input type="checkbox" v-model="persist" />
        保留独立客户端目录和会话记录
      </label>
      <label class="check">
        <input type="checkbox" v-model="preview" />
        仅打印配置，不启动模型或客户端
      </label>
      <details>
        <summary>客户端附加参数</summary>
        <textarea v-model="extras" rows="3" placeholder="每行一个，例如 resume"></textarea>
      </details>
      <p class="failure" v-if="previewError">{{ previewError }}</p>
      <template v-if="generated">
        <pre class="code">{{ generated.command }}</pre>
        <div class="row">
          <button class="primary" @click="copy(generated.command)">
            <Copy :size="14" />
            复制启动命令
          </button>
          <button @click="copy(generated.check)">复制检查命令</button>
        </div>
        <details>
          <summary>查看临时配置</summary>
          <pre class="code">{{ JSON.stringify(generated.profile, null, 2) }}</pre>
        </details>
        <template v-if="delegate">
          <p class="hint">进入主助手后，可按需要引用本地模型。</p>
          <div class="row">
            <code>{{ usage }}</code>
            <button @click="copy(usage)">复制调用提示</button>
          </div>
        </template>
      </template>
      <p v-else-if="!previewError" class="hint">选择服务和模型后生成命令。</p>
      <p v-if="agent === 'vscode'" class="hint">
        VS Code 使用独立用户数据目录中的 chatLanguageModels.json。关闭此窗口会释放本次接口。
      </p>
      <p class="hint">启动器只把选定模型的推理请求转发给服务。客户端自身的文件访问和工具权限由该客户端控制。</p>
    </section>
    <DesktopGateway v-if="mode === 'current'" :model="loaded" />
    <Sheet v-if="secret" title="保存模型推理密钥" @close="secret = ''">
      <div class="stack">
        <p>密钥仅显示一次，请设置到运行助手的终端环境中。</p>
        <input type="password" :value="secret" readonly autocomplete="off" aria-label="模型密钥" />
        <button class="primary" @click="copy(secret)">复制密钥</button>
      </div>
    </Sheet>
  </div>
</template>
<style scoped>
.clients {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(152px, 1fr));
  gap: 8px;
}
.clients button {
  padding: 12px;
  border: 1px solid var(--border);
  border-radius: 10px;
  display: grid;
  gap: 6px;
  justify-content: start;
  text-align: left;
  min-height: 64px;
}
.clients button[aria-pressed='true'] {
  border-color: var(--accent);
  background: var(--tint);
  color: var(--accent);
}
.clients small {
  font-size: 11px;
  color: var(--muted);
  margin-left: 14px;
}
.clients i {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: var(--border);
}
.clients .found {
  background: var(--accent);
}
.pair {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(180px, 1fr));
  gap: 12px;
}
pre.code {
  word-break: break-word;
  white-space: pre-wrap;
  max-height: 320px;
}
</style>
