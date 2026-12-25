<script setup lang="ts">
import { computed, onBeforeUnmount, onDeactivated, ref } from 'vue'
import {
  Boxes,
  Copy,
  ExternalLink,
  KeyRound,
  Loader2,
  MessageSquare,
  Pencil,
  Plus,
  RefreshCw,
  Trash2,
} from 'lucide-vue-next'
import { api, copy, desktop, external, confirmAction, navigate, notify, studioConnected } from '../api'
import { esc, lines, useAction, useLoad, errorText } from './common'
import Sheet from './Sheet.vue'
import Blank from './Blank.vue'
const root = '/api/providers/'
const saved = ref<any[]>([]),
  registry = ref<any[]>([]),
  edit = ref<any>(),
  catalog = ref<any>()
const title = ref(''),
  key = ref(''),
  url = ref(''),
  kind = ref(''),
  headers = ref(''),
  show = ref(''),
  manual = ref(''),
  filter = ref(''),
  query = ref('')
const selected = ref<string[]>([]),
  available = ref<string[]>([])
const clearKey = ref(false),
  usage = ref(false),
  serverTools = ref(false),
  share = ref(false),
  apiType = ref('chat_completions'),
  compact = ref('summary'),
  reasoning = ref(''),
  timeouts = ref<number | string>(''),
  maxTokens = ref<number | string>(''),
  threshold = ref<number | string>('')
const result = ref<any>(),
  flow = ref<any>(),
  callback = ref(''),
  suberror = ref('')
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [a, b] = await Promise.all([api(root), api(root + 'registry?include_oauth=true&include_hidden=true')])
  saved.value = a
  registry.value = b
})
const isSubscription = computed(() => ['github_oauth', 'chatgpt_oauth'].includes(catalog.value?.auth_kind))
const withAPIKey = computed(() => !isSubscription.value && kind.value !== 'claude_agent')
const filtered = computed(() =>
  registry.value
    .filter(
      (p) =>
        !p.available_but_off &&
        (p.display_name + ' ' + p.provider_type).toLowerCase().includes(query.value.toLowerCase())
    )
    .sort((a, b) => Number(b.provider_type === 'custom') - Number(a.provider_type === 'custom'))
)
const models = computed(() =>
  available.value.filter((id) => id.toLowerCase().includes(filter.value.toLowerCase()))
)
const labels: Record<string, string> = { custom: '自定义兼容接口', unsloth_studio: '远程 Studio' }
const path = (p: any) => root + esc(p.id)
const method = computed(() => (edit.value?.auth_kind === 'github_oauth' ? 'github' : 'oauth'))
let timer = 0
function reset() {
  clearTimeout(timer)
  flow.value = null
  callback.value = key.value = headers.value = suberror.value = show.value = ''
  edit.value = undefined
  catalog.value = undefined
  result.value = undefined
}
function close() {
  if (flow.value) api(flowPath(), undefined, 'DELETE').catch(() => {})
  reset()
}
onBeforeUnmount(close)
onDeactivated(close)
function start(p: any, existing?: any) {
  edit.value = existing
  catalog.value = p
  title.value = existing?.display_name || labels[p.provider_type] || p.display_name
  kind.value = p.provider_type
  url.value = existing?.base_url || p.base_url || ''
  key.value = filter.value = ''
  clearKey.value = false
  result.value = null
  selected.value = [...(existing?.models || p.default_models || [])]
  available.value = [
    ...new Set<string>([...(existing?.available_models || []), ...p.default_models, ...selected.value]),
  ]
  manual.value = (existing?.manual_models || []).join('\n')
  headers.value =
    existing && Object.keys(existing.extra_headers || {}).length
      ? JSON.stringify(existing.extra_headers, null, 2)
      : ''
  usage.value = !!existing?.request_usage
  serverTools.value = !!existing?.remote_tools_only
  share.value = !!existing?.shared
  apiType.value = existing?.api_type || 'chat_completions'
  compact.value = existing?.compaction_mode || 'summary'
  reasoning.value = existing?.reasoning_config?.enabled ? existing.reasoning_config.style : ''
  timeouts.value = existing?.first_token_timeout_minutes ?? ''
  maxTokens.value = existing?.max_output_tokens ?? ''
  threshold.value = existing?.auto_compact_percent ?? ''
  show.value = 'form'
}
function customize(p: any) {
  start(
    registry.value.find((x) => x.provider_type === p.provider_type) || {
      ...p,
      default_models: [],
      base_url_editable: true,
      model_ids_editable: true,
    },
    p
  )
}
async function credentials() {
  if (!withAPIKey.value) return {}
  const extra = headers.value.trim() ? JSON.parse(headers.value) : {}
  if (
    !extra ||
    Array.isArray(extra) ||
    typeof extra !== 'object' ||
    Object.values(extra).some((v) => typeof v !== 'string')
  )
    throw new Error('请求头应为 JSON 对象，值应为字符串')
  return {
    base_url: url.value.trim() || undefined,
    api_type: apiType.value,
    extra_headers: extra,
    encrypted_api_key:
      key.value.trim() && !clearKey.value ? await (catalog.value?.native && apiType.value !== 'systemone'
        ? desktop().EncryptCredential(key.value.trim())
        : desktop().EncryptStudioCredential(key.value.trim())) : undefined,
  }
}
function checkConnection(fetchModels = false) {
  perform(async () => {
    result.value = undefined
    const p = edit.value
    const config = { ...(await credentials()), provider_type: kind.value, provider_id: p?.id }
    if (!fetchModels) {
      result.value = await api(root + 'test', {
        ...config,
        model_id: selected.value[0] || lines(manual.value)[0] || undefined,
      })
      return
    }
    const r = await api(root + 'models', config)
    available.value = [...new Set<string>([...r.map((x: any) => x.id), ...selected.value])]
    result.value = { success: true, message: '发现 ' + r.length + ' 个模型，请勾选要在桌面端使用的模型。' }
  })
}
function save() {
  perform(async () => {
    if (!title.value.trim()) return
    const prev = edit.value
    if (
      share.value &&
      !prev?.shared &&
      !(await confirmAction('共享后，其他账户也能通过此连接调用模型并消耗配额。确认继续？'))
    )
      return
    if (prev?.has_api_key && prev.base_url !== url.value.trim() && !clearKey.value && !key.value.trim())
      throw new Error('修改地址时请重新输入密钥或明确清除原密钥')
    const payload = {
      ...(await credentials()),
      display_name: title.value.trim(),
      shared: share.value,
      models: selected.value,
      available_models: available.value,
      manual_models: lines(manual.value),
      ...(prev
        ? { ...(withAPIKey.value ? { clear_api_key: clearKey.value } : {}) }
        : { provider_type: kind.value }),
      ...(isSubscription.value
        ? {}
        : {
            max_output_tokens: maxTokens.value ? Number(maxTokens.value) : null,
            request_usage: usage.value,
            remote_tools_only: serverTools.value,
            ...(kind.value === 'custom'
              ? { reasoning_config: apiType.value === 'chat_completions' && reasoning.value ? { enabled: true, style: reasoning.value } : null }
              : {}),
          }),
      first_token_timeout_minutes: timeouts.value ? Number(timeouts.value) : null,
      auto_compact_percent: threshold.value ? Number(threshold.value) : null,
      compaction_mode: compact.value,
    }
    const p = await api(prev ? path(prev) : root, payload, prev ? 'PUT' : 'POST')
    const login = !prev && isSubscription.value
    reset()
    await reload()
    notify('模型提供商已保存')
    if (login) {
      edit.value = p
      show.value = 'login'
    }
  })
}
function action(p: any, op: string) {
  perform(async () => {
    if (op === 'delete') {
      if (!(await confirmAction('删除「' + p.display_name + '」的配置和已保存的凭据？'))) return
      await api(path(p), undefined, 'DELETE')
    } else if (op === 'signout') {
      if (!(await confirmAction('退出「' + p.display_name + '」登录？'))) return
      await api(path(p) + (p.auth_kind === 'github_oauth' ? '/github' : '/oauth'), undefined, 'DELETE')
    } else await api(path(p), { is_enabled: !p.is_enabled }, 'PUT')
    await reload()
  })
}
function flowPath() {
  return path(edit.value) + '/' + method.value + '/flows/' + esc(flow.value.flow_id)
}
async function updateFlow() {
  const id = flow.value?.flow_id
  if (!id) return
  try {
    const data = method.value === 'github' ? await api(flowPath() + '/poll', {}) : await api(flowPath())
    if (flow.value?.flow_id !== id) return
    flow.value = { ...flow.value, ...data }
    if (data.status === 'connected') {
      reset()
      await reload()
      notify('提供商已登录')
      return
    }
    if (!['failed', 'expired', 'cancelled', 'error'].includes(data.status))
      timer = window.setTimeout(updateFlow, Math.max(1, flow.value.interval || 2) * 1000)
  } catch (e) {
    suberror.value = errorText(e)
  }
}
function login(mode: string) {
  perform(async () => {
    const github = method.value === 'github'
    flow.value = await api(path(edit.value) + '/' + method.value + '/start', github ? {} : { method: mode })
    timer = window.setTimeout(updateFlow, Math.max(1, flow.value.interval || 2) * 1000)
  })
}
function setAll(checked: boolean) {
  const ids = new Set(models.value)
  selected.value = checked ? [...new Set([...selected.value, ...ids])] : selected.value.filter((x) => !ids.has(x))
}
</script>
<template>
  <div class="stack">
    <div class="between">
      <h2>模型提供商</h2>
      <div class="row">
        <button title="刷新" class="icon" @click="reload">
          <RefreshCw :class="{ spin: loading }" :size="15" />
        </button>
        <button
          class="primary"
          @click="
            () => {
              query = ''
              show = 'catalog'
            }
          "
        >
          <Plus :size="15" />
          添加提供商
        </button>
      </div>
    </div>
    <p class="hint">接入云端模型、本地 Ollama 或兼容 OpenAI 的服务，在对话、任务与翻译中使用。</p>
    <p v-if="!studioConnected()" class="hint">
      本机可直接使用以下兼容接口。其他提供商与账户登录需要
      <button @click="navigate('runtime')">启动 Studio</button>
    </p>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-else-if="saved.length">
      <section class="panel stack" v-for="p in saved" :key="p.id">
        <div class="between">
          <div class="fill col">
            <h3 class="truncate">{{ p.display_name }}</h3>
            <span class="hint">
              {{ p.provider_type }} · {{ p.models?.length || 0 }} 个模型
              {{ p.shared_by_owner ? '· 共享连接' : '' }}
            </span>
          </div>
          <button v-if="p.native === false && !studioConnected()" @click="navigate('runtime')">需要 Studio</button>
          <template v-else-if="!p.shared_by_owner">
            <label class="check">
              <input
                type="checkbox"
                :disabled="busy"
                :checked="p.is_enabled"
                @click.prevent="action(p, 'toggle')"
              />
              启用
            </label>
            <button class="icon" title="编辑" @click="customize(p)"><Pencil :size="15" /></button>
            <button class="icon danger" :disabled="busy" title="删除" @click="action(p, 'delete')">
              <Trash2 :size="15" />
            </button>
          </template>
        </div>
        <div class="tools">
          <span v-if="p.has_api_key" class="badge tinted">
            <KeyRound :size="12" />
            已设密钥
          </span>
          <template v-if="p.auth_kind !== 'api_key' && !p.shared_by_owner">
            <button v-if="p.auth_status === 'connected'" class="secondary" @click="action(p, 'signout')">
              退出登录
            </button>
            <button
              class="primary"
              v-else
              @click="
                () => {
                  edit = p
                  show = 'login'
                }
              "
            >
              登录
            </button>
          </template>
          <div class="fill" />
          <button
            v-if="p.is_enabled && (p.models[0] || p.manual_models?.[0])"
            class="secondary"
            @click="navigate('chat', { new: '1', provider: p.id, model: p.models[0] || p.manual_models[0] })"
          >
            <MessageSquare :size="14" />
            对话
          </button>
        </div>
      </section>
    </template>
    <div class="panel" v-else>
      <Blank title="尚未添加提供商" :loading="loading" :icon="Boxes" info="本地模型不需要配置提供商。" />
      <div class="grid2">
        <button
          class="secondary"
          v-for="p of filtered.filter((x) =>
            ['openai', 'custom', 'anthropic', 'ollama', 'deepseek', 'qwen', 'gemini'].includes(x.provider_type)
          )"
          @click="start(p)"
        >
          {{ labels[p.provider_type] || p.display_name }}
          <Plus :size="13" />
        </button>
      </div>
    </div>
    <Sheet v-if="show === 'catalog'" title="添加提供商" :width="650" @close="close">
      <div class="stack">
        <input type="search" placeholder="搜索名称" v-model.trim="query" autofocus />
        <div class="grid2">
          <button class="service secondary" v-for="p in filtered" :key="p.provider_type" @click="start(p)">
            <span class="col fill">
              <b class="truncate">{{ labels[p.provider_type] || p.display_name }}</b>
              <span class="hint">{{ p.auth_kind === 'api_key' ? 'API 接口' : '账户授权' }}</span>
            </span>
            <Plus :size="15" />
          </button>
        </div>
        <p class="hint" v-if="!filtered.length">没有找到匹配的提供商。</p>
      </div>
    </Sheet>
    <Sheet
      v-if="show === 'form' && catalog"
      :busy="busy"
      :title="edit ? '编辑提供商' : '添加 ' + (labels[kind] || catalog.display_name)"
      :width="640"
      @close="close"
    >
      <form class="stack" id="provider-form" @submit.prevent="save">
        <label>
          显示名称
          <input v-model="title" maxlength="120" required autofocus />
        </label>
        <template v-if="withAPIKey">
          <label>
            服务地址
            <input
              v-model.trim="url"
              @input="edit && (headers = '')"
              type="url"
              :readonly="catalog.base_url_editable === false"
              :required="!catalog.base_url"
              placeholder="https://example.com/v1"
            />
          </label>
          <label>
            API 密钥
            <div class="row">
              <input
                type="password"
                :disabled="clearKey"
                autocomplete="new-password"
                v-model="key"
                :placeholder="edit?.has_api_key ? '已设置，留空保留' : '服务无需密钥时可留空'"
              />
              <button
                type="button"
                class="secondary"
                v-if="catalog.api_key_url"
                @click="external(catalog.api_key_url)"
              >
                获取密钥
                <ExternalLink :size="13" />
              </button>
            </div>
          </label>
          <label v-if="edit?.has_api_key" class="check">
            <input type="checkbox" v-model="clearKey" />
            清除已存密钥
          </label>
          <label
            v-if="['openai', 'custom', 'qwen', 'deepseek', 'vllm', 'azure', 'llama_cpp', 'ollama', 'unsloth_studio'].includes(kind)"
          >
            请求协议
            <select v-model="apiType">
              <option value="chat_completions">Chat Completions</option>
              <option value="responses">Responses</option>
              <option v-if="kind === 'custom' || apiType === 'systemone'" value="systemone">SystemOne</option>
            </select>
          </label>
          <div class="tools">
            <button type="button" class="secondary" :disabled="busy || clearKey" @click="checkConnection()">
              测试连接
            </button>
            <button type="button" class="secondary" @click="checkConnection(true)" :disabled="busy || clearKey">
              <RefreshCw :size="14" />
              读取模型
            </button>
          </div>
        </template>
        <p v-else-if="isSubscription" class="callout">
          保存后使用供应商的登录页面完成授权。该连接由当前 Studio 运行时管理。
        </p>
        <p v-if="catalog.native" class="hint">选择模型后，测试连接会发送一条简短请求，可能产生费用。附加请求头仅用于非敏感信息。</p>
        <div v-if="result" :class="result.success ? 'callout' : 'failure'">{{ result.message }}</div>
        <div v-if="available.length" class="stack">
          <div class="tools">
            <h3>选择模型 · {{ selected.length }}</h3>
            <div class="fill" />
            <input v-if="available.length > 6" type="search" placeholder="筛选模型" v-model="filter" />
            <button type="button" @click="setAll(true)">全选</button>
            <button type="button" @click="setAll(false)">取消选择</button>
          </div>
          <div class="modelset">
            <label class="check" v-for="m in models" :key="m">
              <input type="checkbox" v-model="selected" :value="m" />
              <span>{{ m }}</span>
            </label>
          </div>
        </div>
        <label v-if="catalog.model_ids_editable && !isSubscription">
          手动添加模型 ID
          <textarea v-model="manual" placeholder="每行一个" rows="2"></textarea>
        </label>
        <details>
          <summary>上下文与高级设置</summary>
          <div class="stack">
            <div class="grid2">
              <label>
                压缩模式
                <select v-model="compact">
                  <option value="summary">摘要</option>
                  <option value="rolling">滚动窗口</option>
                  <option value="checkpoint">检查点</option>
                </select>
              </label>
              <label>
                压缩阈值（%）
                <input type="number" min="1" max="100" v-model.number="threshold" placeholder="默认" />
              </label>
              <label>
                首个令牌超时（分钟）
                <input type="number" min="1" max="10080" v-model.number="timeouts" placeholder="默认" />
              </label>
              <label v-if="!isSubscription">
                输出上限（tokens）
                <input type="number" min="1" v-model.number="maxTokens" placeholder="模型默认" />
              </label>
            </div>
            <label v-if="kind === 'custom' && apiType === 'chat_completions'">
              思考模式参数
              <select v-model="reasoning">
                <option value="">默认</option>
                <option
                  v-for="k in [
                    'reasoning_effort',
                    'reasoning',
                    'thinking',
                    'chat_template_kwargs.enable_thinking',
                  ]"
                >
                  {{ k }}
                </option>
              </select>
            </label>
            <label v-if="withAPIKey">
              附加请求头 JSON
              <textarea class="mono" v-model="headers" spellcheck="false" rows="2" placeholder="{}"></textarea>
            </label>
            <div class="tools">
              <template v-if="!isSubscription">
                <label class="check">
                  <input type="checkbox" v-model="usage" />
                  请求用量
                </label>
                <label class="check">
                  <input type="checkbox" v-model="serverTools" />
                  仅远程工具
                </label>
              </template>
              <label class="check">
                <input type="checkbox" v-model="share" />
                共享给其他账户
              </label>
            </div>
          </div>
        </details>
      </form>
      <template #footer>
        <button :disabled="busy" @click="close">取消</button>
        <button class="primary" form="provider-form" :disabled="busy || !title.trim()">
          <Loader2 v-if="busy" class="spin" :size="14" />
          保存
        </button>
      </template>
    </Sheet>
    <Sheet v-if="show === 'login'" title="账户授权" :busy="busy" @close="close">
      <div class="stack">
        <template v-if="!flow">
          <p>选择 {{ edit.display_name }} 的登录方式。</p>
          <div class="tools">
            <button class="primary" v-if="method === 'oauth'" @click="login('browser')" :disabled="busy">
              浏览器登录
            </button>
            <button class="secondary" @click="login('device')" :disabled="busy">设备代码登录</button>
          </div>
        </template>
        <template v-else>
          <div v-if="flow.user_code" class="between subtle">
            <b class="mono">{{ flow.user_code }}</b>
            <button @click="copy(flow.user_code)">
              <Copy :size="15" />
              复制设备代码
            </button>
          </div>
          <button
            v-if="flow.authorization_url || flow.verification_url || flow.verification_uri"
            class="secondary"
            @click="external(flow.authorization_url || flow.verification_url || flow.verification_uri)"
          >
            打开登录页
            <ExternalLink :size="14" />
          </button>
          <p class="callout">{{ suberror || flow.message || flow.status || '等待登录' }}</p>
          <form
            v-if="flow.method === 'browser'"
            class="row"
            @submit.prevent="api(flowPath() + '/complete', { callback_url: callback }).then(() => (callback = ''))"
          >
            <input type="password" v-model.trim="callback" required placeholder="浏览器无法返回时粘贴回调地址" />
            <button class="secondary">完成授权</button>
          </form>
        </template>
      </div>
    </Sheet>
  </div>
</template>
<style scoped>
.service {
  justify-content: space-between;
  text-align: left;
  padding: 12px 14px;
}
.service .hint {
  font-size: 11px;
}
.modelset {
  display: grid;
  gap: 8px;
  max-height: 185px;
  overflow: auto;
  background: var(--soft);
  border-radius: 10px;
  padding: 12px 15px;
}
.modelset span {
  overflow-wrap: anywhere;
}
</style>
