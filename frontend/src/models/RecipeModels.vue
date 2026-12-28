<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onMounted, ref } from 'vue'
import { Cable, Check, Cpu, Network, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, nativeOwner } from '../api'
import { errorText } from './catalog'
import { useRecipeLaunch } from './recipeLaunch'
import { modelKey } from '../chat/protocol'
import {
  clone,
  hasLiteralSecret,
  isMap,
  modelDefaults,
  networkNotice,
  prefix,
  providerDefaults,
  uniqueName,
  type Config,
  type Recipe,
} from './recipe'
import CatalogDialog from './CatalogDialog.vue'
import RecipeJson from './RecipeJson.vue'

const props = defineProps<{ recipe: Recipe; index?: number }>()
const emit = defineEmits<{ close: []; save: [value: Recipe] }>()
const draft = ref(clone(props.recipe))
const tab = ref<'models' | 'tools'>('models')
const index = ref(props.index || 0)
const model = computed<Config | undefined>(() => draft.value.model_configs[index.value])
const params = computed(() => model.value?.inference_parameters)
const service = computed<Config | undefined>(() =>
  draft.value.model_providers.find((p) => p.name === model.value?.provider)
)
const local = computed(() => service.value?.is_local === true)
const used = computed(() => draft.value.model_configs.filter((m) => m.provider === service.value?.name).length)
const loaded = ref<{ id: string; quant?: string }[]>([])
const runtime = useRecipeLaunch()
const current = computed(() => runtime.locate(model.value?.model, model.value?.gguf_variant))
const encoder = ref<string>()
interface SavedConnection {
  id: string
  display_name: string
  endpoint: string
  models: string[]
}
const connections = ref<SavedConnection[]>([])
const bound = computed(() =>
  connections.value.find((c) => c.id === service.value?.bq_provider_id && c.endpoint === service.value.endpoint)
)
const selectedSource = computed(() =>
  local.value
    ? 'local'
    : bound.value
      ? 'saved:' + bound.value.id
      : service.value?.bq_provider_id
        ? 'unavailable'
        : 'custom'
)
const form = ref<HTMLFormElement>()
const error = ref('')
const busy = ref(false)
const tools = ref<{
  providers: { name: string; tools: string[]; error?: string }[]
  duplicate_tools: Record<string, string[]>
}>()
const aliases = new Map(draft.value.model_configs.map((m) => [m, m.alias]))
const existing = () => [
  ...draft.value.columns.map((c) => c.name),
  ...draft.value.processors.map((c) => c.name),
  ...draft.value.model_configs.map((m) => m.alias),
  ...draft.value.model_providers.map((p) => p.name),
]
for (const m of draft.value.model_configs) {
  if (!isMap(m.inference_parameters)) m.inference_parameters = {}
  if (!m.provider && draft.value.model_providers.length) m.provider = draft.value.model_providers[0].name
}
function add(local: boolean) {
  if (!check()) return
  const d = draft.value
  let provider = local && d.model_providers.find((p) => p.is_local === true)
  if (!provider) {
    const name = uniqueName(local ? 'local' : 'remote', existing())
    provider = local ? providerDefaults(name) : { name, provider_type: 'openai', is_local: false, endpoint: '' }
    d.model_providers.push(provider)
  }
  const missing = d.columns.find((c) => c.model_alias && !existing().includes(c.model_alias))?.model_alias
  const config = modelDefaults(provider.name, missing || uniqueName('generator', existing()))
  if (!local) config.model = ''
  index.value = d.model_configs.push(config) - 1
}
function changeSource(event: Event) {
  const m = model.value
  const previous = service.value
  if (!m || !previous) return
  const source = (event.target as HTMLSelectElement).value
  const saved = connections.value.find((c) => 'saved:' + c.id === source)
  const providers = draft.value.model_providers
  const name = used.value === 1 ? previous.name : uniqueName(source === 'local' ? 'local' : 'remote', existing())
  const next = providerDefaults(name)
  if (source !== 'local') {
    next.is_local = false
    next.endpoint = saved?.endpoint || ''
    if (saved) next.bq_provider_id = saved.id
  }
  if (used.value === 1) providers.splice(providers.indexOf(previous), 1, next)
  else providers.push(next)
  m.provider = next.name
  m.model = source === 'local' ? 'local' : saved?.models[0] || ''
  delete m.gguf_variant
  error.value = ''
}
function check() {
  error.value = ''
  if (!form.value?.reportValidity()) return false
  const value = model.value
  if (!value || tab.value === 'tools') return true
  const names = [...existing()]
  names.splice(names.indexOf(value.alias), 1)
  if (uniqueName(value.alias, names) !== value.alias) {
    error.value = '模型别名重复，请更名。'
    return false
  }
  return true
}
function remove() {
  const d = draft.value
  const [removed] = d.model_configs.splice(index.value, 1)
  if (!d.model_configs.some((m) => m.provider === removed.provider))
    d.model_providers = d.model_providers.filter((p) => p.name !== removed.provider)
  index.value = Math.max(0, index.value - 1)
  error.value = ''
}
function changeType(value: string) {
  const p = params.value
  for (const k of ['max_tokens', 'temperature', 'top_p', 'dimensions', 'encoding_format']) delete p[k]
  p.generation_type = value
}
function pick(id: string) {
  const m = model.value
  if (!m) return
  m.model = id
  m.gguf_variant = loaded.value.find((item) => item.id === id)?.quant
}
function localWeight(key: string) {
  const option = runtime.local.local.find((item) => modelKey(item) === key)
  const selected = model.value
  if (!selected || !option) return
  selected.model = option.id
  selected.gguf_variant = option.quant
}
async function loadHere() {
  const item = current.value
  if (!item || runtime.local.loading) return
  if (!(await confirmAction('在本机加载 ' + item.name + '？已在使用的模型将继续保留。'))) return
  if (await runtime.local.load(item, true)) await residents()
}
async function residents() {
  try {
    await runtime.local.refresh()
    loaded.value = runtime.local.local.filter((m) => m.loaded)
    encoder.value = (await api<{ id?: string }>('/api/settings/embedding-model').catch(() => ({ id: '' }))).id
    if (nativeOwner()) {
      connections.value = (await api<{ providers: SavedConnection[] }>(prefix + '/providers')).providers
    }
  } catch (e) {
    error.value = errorText(e)
  }
}
function addTools() {
  const id = uniqueName(
    'server',
    draft.value.mcp_providers.map((p) => p.name)
  )
  const alias = uniqueName(
    'tools',
    draft.value.tool_configs.map((a) => a.tool_alias)
  )
  draft.value.mcp_providers.push({ name: id, provider_type: 'streamable_http', endpoint: '', api_key_env: '' })
  draft.value.tool_configs.push({ tool_alias: alias, providers: [id], max_tool_call_turns: 5, timeout_sec: 30 })
}
async function listTools() {
  if (!check()) return
  const data = draft.value.mcp_providers
  if (!data.every(isMap)) {
    error.value = '请检查 MCP 服务配置。'
    return
  }
  const details = networkNotice({ ...draft.value, model_providers: [], columns: [], seed_config: undefined })
  if (
    !(await confirmAction('将使用当前连接配置读取工具列表。仅连接你信任的服务。\n\n' + details, '连接 MCP 服务'))
  )
    return
  busy.value = true
  tools.value = undefined
  try {
    tools.value = await api(prefix + '/mcp/tools', { mcp_providers: data, timeout_sec: 15 })
  } catch (e) {
    error.value = errorText(e)
  } finally {
    busy.value = false
  }
}
function apply() {
  if (!check()) return
  const d = draft.value
  if (!d.mcp_providers.every(isMap) || !d.tool_configs.every(isMap)) {
    error.value = 'MCP 服务和工具集都需要对象数组。'
    return
  }
  if (hasLiteralSecret([d.mcp_providers, d.model_providers])) {
    error.value = '为避免密钥随配方保存，请使用 api_key_env 指定环境变量名。'
    return
  }
  const remap = new Map<string, string>()
  for (const m of d.model_configs) {
    const old = aliases.get(m)
    if (old) remap.set(old, m.alias)
    if (!m.gguf_variant) delete m.gguf_variant
    const p = m.inference_parameters
    for (const key of ['max_tokens', 'temperature', 'top_p', 'timeout', 'max_parallel_requests', 'dimensions'])
      if (p[key] === '') delete p[key]
  }
  for (const c of d.columns)
    if (c.model_alias && remap.has(c.model_alias)) c.model_alias = remap.get(c.model_alias)
  emit('save', clone(d))
}
onMounted(residents)
</script>
<template>
  <CatalogDialog title="模型与工具" :locked="busy" :width="805" @close="emit('close')">
    <form ref="form" @submit.prevent="apply">
      <div class="tabs">
        <button type="button" :class="{ chosen: tab === 'models' }" @click="check() && (tab = 'models')">
          <Cpu :size="15" />
          生成模型
          <em>{{ draft.model_configs.length }}</em>
        </button>
        <button type="button" :class="{ chosen: tab === 'tools' }" @click="check() && (tab = 'tools')">
          <Network :size="15" />
          MCP 工具
          <em>{{ draft.tool_configs.length }}</em>
        </button>
      </div>
      <div v-if="tab === 'models'" class="split">
        <div class="choices">
          <button
            type="button"
            v-for="(m, i) in draft.model_configs"
            :key="i"
            :class="{ chosen: index === i }"
            @click="check() && (index = i)"
          >
            <span class="truncate">{{ m.alias || '未命名' }}</span>
            <span class="hint truncate">{{ m.model === 'local' ? '当前本地模型' : m.model || '外部服务' }}</span>
          </button>
          <button type="button" class="secondary" @click="add(true)">
            <Plus :size="15" />
            本地模型
          </button>
          <button type="button" class="secondary" @click="add(false)">
            <Plus :size="15" />
            外部服务
          </button>
        </div>
        <div v-if="model" class="fields" :key="index">
          <label class="field">
            模型别名
            <input required v-model.trim="model.alias" placeholder="generator" />
          </label>
          <label class="field">
            用途
            <select
              :value="params.generation_type || 'chat-completion'"
              @change="changeType(($event.target as HTMLSelectElement).value)"
            >
              <option value="chat-completion">对话生成</option>
              <option value="embedding">向量嵌入</option>
              <option value="image">生成图像</option>
            </select>
          </label>
          <p v-if="!service" class="note wide">当前模型未指定服务连接。可在配方 JSON 中添加 provider。</p>
          <label v-if="service && nativeOwner()" class="field wide">
            模型来源
            <select :value="selectedSource" @change="changeSource">
              <option value="local">本机模型</option>
              <option value="custom">自定义 OpenAI 兼容端点</option>
              <option v-if="service.bq_provider_id && !bound" :value="selectedSource" disabled>
                原连接已变更或不可用，请重新选择
              </option>
              <option v-for="c in connections" :value="'saved:' + c.id" :key="c.id">
                已保存 · {{ c.display_name }} · {{ c.endpoint }}
              </option>
            </select>
          </label>
          <template v-if="service && local">
            <div class="wide" v-if="params.generation_type === 'embedding'">
              <p class="hint">工作区嵌入模型 · {{ encoder || '还没有设置' }}</p>
              <button type="button" :disabled="!encoder" class="secondary" @click="pick('local:embedding')">
                使用工作区嵌入模型
              </button>
            </div>
            <div v-else-if="params.generation_type === 'image'" class="wide">
              <p class="hint">请在多媒体页选用图像生成模型。</p>
              <button type="button" class="secondary" @click="pick('local')">使用当前图像模型</button>
            </div>
            <div v-else class="wide">
              <div class="row">
                <span class="hint push">在此加载，或在运行配方时确认加载。</span>
                <button type="button" class="link" @click="residents">
                  <RefreshCw :size="13" />
                  刷新
                </button>
              </div>
              <div class="wrap-row loaded">
                <button
                  type="button"
                  class="pill"
                  :class="{ positive: model.model === 'local' }"
                  @click="pick('local')"
                >
                  当前模型
                </button>
                <button
                  type="button"
                  v-for="r in loaded"
                  :key="r.id"
                  class="pill"
                  :class="{ positive: model.model === r.id }"
                  @click="pick(r.id)"
                >
                  {{ r.id }} {{ r.quant }}
                </button>
                <span v-if="!loaded.length" class="hint">暂无已加载模型。</span>
              </div>
              <div class="row">
                <select
                  class="fill"
                  aria-label="配方本机模型"
                  :disabled="runtime.local.scanning || !!runtime.local.loading"
                  :value="current ? modelKey(current) : ''"
                  @change="localWeight(($event.target as HTMLSelectElement).value)"
                >
                  <option value="" disabled>从本机模型库选择</option>
                  <option v-for="m in runtime.local.local" :value="modelKey(m)" :key="modelKey(m)">
                    {{ m.name }} {{ m.quant }} {{ m.loaded ? '· 已加载' : '' }}
                  </option>
                </select>
                <button
                  v-if="runtime.local.loading"
                  type="button"
                  class="secondary"
                  @click="runtime.local.cancelLoad"
                >
                  取消加载
                </button>
                <button
                  v-else
                  type="button"
                  class="secondary"
                  :disabled="!current || current.loaded"
                  @click="loadHere"
                >
                  立即加载
                </button>
              </div>
              <p class="hint" v-if="runtime.local.loading">
                {{ runtime.local.loading.phase }} · {{ Math.round(runtime.local.loading.fraction * 100) }}%
              </p>
              <p class="hint" v-if="runtime.local.error">{{ runtime.local.error }}</p>
            </div>
            <label class="field">
              模型标识
              <input v-model.trim="model.model" required placeholder="local" />
            </label>
            <label class="field">
              GGUF 量化（可选）
              <input v-model.trim="model.gguf_variant" placeholder="Q4_K_M" />
            </label>
          </template>
          <template v-else-if="service?.bq_provider_id && nativeOwner()">
            <label class="field wide">
              服务端模型名
              <select v-if="bound?.models.length" required v-model="model.model">
                <option v-for="id in bound.models" :key="id" :value="id">{{ id }}</option>
              </select>
              <input v-else required v-model.trim="model.model" placeholder="模型 ID" />
            </label>
            <p class="hint wide">运行时使用本机保存的连接。配方只记录连接标识与端点，密钥不会随配方导出。</p>
          </template>
          <template v-else-if="service">
            <label class="field wide">
              服务端点 · {{ service.name }}
              <input
                required
                type="text"
                pattern="https?://.+"
                v-model.trim="service.endpoint"
                placeholder="https://example.com/v1"
              />
            </label>
            <label class="field">
              协议
              <input required v-model.trim="service.provider_type" placeholder="openai" />
            </label>
            <label class="field">
              密钥环境变量名
              <input
                v-model.trim="service.api_key_env"
                placeholder="MY_API_KEY"
                pattern="[A-Za-z_][A-Za-z_0-9]*"
              />
            </label>
            <label class="field wide">
              服务端模型名
              <input required v-model.trim="model.model" placeholder="模型 ID" />
            </label>
            <p class="hint wide">
              运行时从进程环境读取密钥。{{
                used > 1 ? '此服务的端点与密钥设置会同时应用到 ' + used + ' 个别名。' : ''
              }}
            </p>
          </template>
          <template v-if="!params.generation_type || params.generation_type === 'chat-completion'">
            <label v-if="!isMap(params.temperature)" class="field">
              温度
              <input type="number" step="0.01" min="0" v-model.number="params.temperature" placeholder="默认" />
            </label>
            <label v-if="!isMap(params.top_p)" class="field">
              Top P
              <input type="number" step="0.01" min="0" max="1" v-model.number="params.top_p" placeholder="默认" />
            </label>
            <label class="field">
              最大输出 Token
              <input type="number" min="1" v-model.number="params.max_tokens" placeholder="默认" />
            </label>
          </template>
          <label v-if="params.generation_type === 'embedding'" class="field">
            向量维数
            <input type="number" min="1" v-model.number="params.dimensions" placeholder="默认" />
          </label>
          <label class="field">
            并发请求
            <input type="number" min="1" v-model.number="params.max_parallel_requests" placeholder="4" />
          </label>
          <label class="field">
            超时秒数
            <input type="number" min="1" v-model.number="params.timeout" placeholder="默认" />
          </label>
          <label class="check">
            <input type="checkbox" v-model="model.skip_health_check" />
            跳过健康检查
          </label>
          <div class="wide">
            <button type="button" class="danger" @click="remove">
              <Trash2 :size="15" />
              移除此模型
            </button>
          </div>
        </div>
        <div v-else class="empty">
          <span class="empty-mark"><Cpu :size="21" /></span>
          <h3>添加模型连接</h3>
          <p>使用已加载的模型，或连接外部 API。生成列通过别名调用模型，采样和表达式可以独立运行。</p>
        </div>
      </div>
      <div v-else class="stack">
        <div class="wrap-row">
          <button type="button" class="secondary" @click="addTools">
            <Plus :size="15" />
            添加配置
          </button>
          <button
            type="button"
            class="secondary"
            :disabled="!draft.mcp_providers.length || busy"
            @click="listTools"
          >
            <Cable :size="15" />
            {{ busy ? '正在连接' : '读取工具列表' }}
          </button>
          <span class="hint">支持 streamable_http、sse 和获准运行的 stdio 服务。</span>
        </div>
        <div class="fields">
          <RecipeJson label="MCP 服务" v-model="draft.mcp_providers" :rows="14" />
          <RecipeJson label="工具集" v-model="draft.tool_configs" :rows="14" />
        </div>
        <p class="hint">
          工具集通过 providers 引用服务名。可添加 allow_tools
          数组限制可用工具。保存后在生成列的高级设置中选择工具集。
          <template v-if="nativeOwner()">本机 stdio 命令需要绝对路径，每次调用需在运行窗口确认。</template>
        </p>
        <div v-for="p in tools?.providers?.filter(Boolean)" :key="p.name" class="wrap-row">
          <b>{{ p.name }}</b>
          <span v-if="p.error" class="bad">{{ p.error }}</span>
          <span v-for="t in p.tools" :key="t" class="pill">{{ t }}</span>
        </div>
      </div>
      <div v-if="error" class="error-box">{{ translateUI(error) }}</div>
    </form>
    <template #footer>
      <button :disabled="busy" @click="emit('close')">取消</button>
      <button class="primary" :disabled="busy" @click="apply">
        <Check :size="15" />
        应用配置
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.tabs {
  margin-top: -6px;
}
.split {
  display: grid;
  grid-template-columns: 174px minmax(0, 1fr);
  gap: 20px;
}
.choices {
  display: flex;
  flex-direction: column;
  gap: 7px;
  border-right: var(--cat-line);
  padding-right: 15px;
}
.choices button {
  font-size: 13px;
  justify-content: start;
  text-align: left;
}
.choices button:not(.secondary) {
  align-items: stretch;
  flex-direction: column;
  gap: 3px;
}
.choices .chosen {
  background: var(--tint);
  color: var(--accent);
}
.loaded {
  margin-top: 8px;
}
.loaded button:hover {
  box-shadow: inset 0 0 0 1px var(--accent);
}
.error-box {
  margin: 12px 0 0;
}
</style>
