<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onBeforeUnmount, onDeactivated, reactive, ref } from 'vue'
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
import { api, copy, desktop, external, confirmAction, navigate, notify } from '../api'
import { esc, lines, useAction, useLoad, errorText } from './common'
import Sheet from './Sheet.vue'
import Blank from './Blank.vue'
import ProviderInfo from './ProviderInfo.vue'
import ClaudeSetup from './ClaudeSetup.vue'
import { accountKey, remote, user } from '../web'
const clientID = ref('')
const welcome = ref(false)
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
const mediaKinds = ['image', 'video'] as const
type MediaKind = (typeof mediaKinds)[number]
const mediaLabels = { image: '生图模型', video: '视频模型' }
const modelKind = ref<'chat' | MediaKind>('chat')
const media = reactive({
  image: { selected: [] as string[], available: [] as string[], manual: '' },
  video: { selected: [] as string[], available: [] as string[], manual: '' },
})
const mediaEnabled = computed(
  () => catalog.value?.native && !catalog.value?.local_account && apiType.value !== 'systemone'
)
const activeMedia = computed(() =>
  mediaEnabled.value && modelKind.value !== 'chat' ? media[modelKind.value] : null
)
const choices = computed(() => activeMedia.value?.available ?? available.value)
const checked = computed({
  get: () => activeMedia.value?.selected ?? selected.value,
  set: (ids: string[]) => {
    if (activeMedia.value) activeMedia.value.selected = ids
    else selected.value = ids
  },
})
function selectKind(group: typeof modelKind.value) {
  modelKind.value = group
  filter.value = ''
}
function mediaFields() {
  if (!mediaEnabled.value) return {}
  const fields: Record<string, string[]> = {}
  for (const group of mediaKinds) {
    const state = media[group]
    const ids = [...new Set([...state.selected, ...lines(state.manual)])]
    fields[group + '_models'] = ids
    fields['available_' + group + '_models'] = [...new Set([...state.available, ...ids])]
  }
  return fields
}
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
const models = computed(() => choices.value.filter((id) => id.toLowerCase().includes(filter.value.toLowerCase())))
const labels: Record<string, string> = { custom: '自定义兼容接口' }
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
  clientID.value = existing?.oauth_client_id || ''
  url.value = existing?.base_url || p.base_url || ''
  key.value = filter.value = ''
  clearKey.value = false
  result.value = null
  selected.value = [...(existing?.models || p.default_models || [])]
  available.value = [
    ...new Set<string>([
      ...(existing?.available_models || []),
      ...p.default_models,
      ...(p.extra_models || []),
      ...selected.value,
    ]),
  ]
  manual.value = (existing?.manual_models || []).join('\n')
  selectKind('chat')
  for (const group of mediaKinds) {
    const state = media[group]
    state.selected = [...(existing?.[group + '_models'] || [])]
    state.available = [
      ...new Set<string>([...(existing?.['available_' + group + '_models'] || []), ...state.selected]),
    ]
    state.manual = ''
  }
  headers.value =
    existing && Object.keys(existing.extra_headers || {}).length
      ? JSON.stringify(existing.extra_headers, null, 2)
      : ''
  usage.value = !!existing?.request_usage
  serverTools.value = !!existing?.remote_tools_only
  share.value = !!existing?.shared
  apiType.value = existing?.api_type || p.api_type || 'chat_completions'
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
      key.value.trim() && !clearKey.value ? await desktop().EncryptCredential(key.value.trim()) : undefined,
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
    const withMedia = mediaEnabled.value
    const data = await api(root + 'models', withMedia ? { ...config, include_media_models: true } : config)
    filter.value = ''
    const r = Array.isArray(data) ? data : data.models
    available.value = [...new Set<string>([...r.map((x: any) => x.id), ...selected.value])]
    if (!withMedia || Array.isArray(data)) {
      result.value = { success: true, message: '发现 ' + r.length + ' 个模型，请勾选要在桌面端使用的模型。' }
      return
    }
    for (const group of mediaKinds) {
      const state = media[group]
      const ids = data[group + '_models'] as string[]
      if (!state.available.length) state.selected = [...ids]
      if (!data.media_warning) state.available = [...new Set([...ids, ...state.selected])]
    }
    result.value = {
      success: !data.media_warning,
      message:
        data.media_warning ||
        `已读取 ${r.length} 个通用模型、${data.image_models.length} 个生图模型、${data.video_models.length} 个视频模型。`,
    }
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
      shared: !catalog.value?.local_account && share.value,
      oauth_client_id: kind.value === 'github_copilot' ? clientID.value.trim() : undefined,
      models: selected.value,
      available_models: available.value,
      manual_models: lines(manual.value),
      ...mediaFields(),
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
              ? {
                  reasoning_config:
                    apiType.value === 'chat_completions' && reasoning.value
                      ? { enabled: true, style: reasoning.value }
                      : null,
                }
              : {}),
          }),
      first_token_timeout_minutes: timeouts.value ? Number(timeouts.value) : null,
      auto_compact_percent: threshold.value ? Number(threshold.value) : null,
      compaction_mode: compact.value,
    }
    if (
      kind.value === 'claude_agent' &&
      !prev &&
      !(await confirmAction(
        '启用后，发送给此连接的文本和上下文会交给已登录的本机 Claude Code 并使用其账户额度。BQTrain 会禁用本机客户端的工具和项目配置。'
      ))
    )
      return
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
      const loggedOut = await api(
        path(p) + (p.auth_kind === 'github_oauth' ? '/github' : '/oauth'),
        undefined,
        'DELETE'
      )
      if (loggedOut.message) notify(loggedOut.message, 'info')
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
      const item = edit.value
      reset()
      await reload()
      notify('提供商已登录')
      if (item?.provider_type === 'openai_codex') {
        const key = accountKey('bq-chatgpt-welcome')
        if (localStorage.getItem(key) !== '1') {
          welcome.value = true
          localStorage.setItem(key, '1')
        }
      }
      try {
        const next = await api(path(item) + '/catalog', {})
        await reload()
        notify('已同步 ' + next.count + ' 个模型')
      } catch {
        notify('账户已授权，请在提供商卡片点击“同步模型信息”重试。', 'info')
      }
      return
    }
    if (!['failed', 'expired', 'cancelled', 'error'].includes(data.status))
      timer = window.setTimeout(updateFlow, Math.max(1, flow.value.interval || 2) * 1000)
  } catch (e) {
    suberror.value = errorText(e)
  }
}
function completeLogin() {
  void perform(async () => {
    try {
      await api(flowPath() + '/complete', { callback_url: callback.value })
      callback.value = ''
      clearTimeout(timer)
      await updateFlow()
    } catch (e) {
      suberror.value = errorText(e)
    }
  })
}
function login(mode: string) {
  perform(async () => {
    suberror.value = ''
    const github = method.value === 'github'
    flow.value = await api(path(edit.value) + '/' + method.value + '/start', github ? {} : { method: mode })
    timer = window.setTimeout(updateFlow, Math.max(1, flow.value.interval || 2) * 1000)
  })
}
function setAll(all: boolean) {
  const ids = new Set(models.value)
  checked.value = all ? [...new Set([...checked.value, ...ids])] : checked.value.filter((x) => !ids.has(x))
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
    <p class="hint">接入云端模型、本地 Ollama 或兼容 OpenAI 的服务，在对话、多媒体、任务与翻译中使用。</p>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-else-if="saved.length">
      <section class="panel stack" v-for="p in saved" :key="p.id">
        <div class="between">
          <div class="fill col">
            <h3 class="truncate">{{ p.display_name }}</h3>
            <span class="hint">
              {{ p.provider_type }} · {{ new Set([...(p.models || []), ...(p.manual_models || [])]).size }} 个模型
              <template v-if="p.native && p.image_models?.length">
                · {{ p.image_models.length }} 个生图模型
              </template>
              <template v-if="p.native && p.video_models?.length">
                · {{ p.video_models.length }} 个视频模型
              </template>
              {{ p.shared_by_owner ? '· 共享连接' : '' }}
            </span>
          </div>
          <template v-if="!p.shared_by_owner">
            <button v-if="p.available_but_off" @click="navigate('settings', { tab: 'developer' })">
              在开发者模式中开启
            </button>
            <label v-else class="check">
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
          <template v-if="['github_oauth', 'chatgpt_oauth'].includes(p.auth_kind) && !p.shared_by_owner">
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
          <template v-for="group in mediaKinds" :key="group">
            <button
              v-if="p.native && p.is_enabled && p[group + '_models']?.length"
              class="secondary"
              @click="navigate('media', { type: group, provider: p.id, model: p[group + '_models'][0] })"
            >
              {{ group === 'image' ? '生成图片' : '生成视频' }}
            </button>
          </template>
          <button
            v-if="!p.available_but_off && p.is_enabled && (p.models[0] || p.manual_models?.[0])"
            class="secondary"
            @click="navigate('chat', { new: '1', provider: p.id, model: p.models[0] || p.manual_models[0] })"
          >
            <MessageSquare :size="14" />
            对话
          </button>
        </div>
        <ProviderInfo v-if="user?.owner !== false && !remote" :provider="p" @reload="reload" />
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
          {{ translateUI(labels[p.provider_type] || p.display_name) }}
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
              <b class="truncate">{{ translateUI(labels[p.provider_type] || p.display_name) }}</b>
              <span class="hint">
                {{
                  p.auth_kind === 'api_key'
                    ? p.category || 'API 接口'
                    : p.auth_kind === 'claude_agent'
                      ? '使用本机 CLI'
                      : '账户授权'
                }}
              </span>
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
            v-if="['openai', 'custom', 'qwen', 'deepseek', 'vllm', 'azure', 'llama_cpp', 'ollama'].includes(kind)"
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
        <template v-else-if="kind === 'github_copilot'">
          <label>
            GitHub OAuth 应用客户端 ID
            <input
              v-model.trim="clientID"
              required
              maxlength="100"
              :readonly="edit?.auth_status === 'connected'"
              placeholder="需要启用设备授权"
            />
          </label>
          <p class="hint">
            登录需要你自己的 GitHub 应用。读取模型和发送请求还需要本机已安装官方 Copilot CLI。
            <button type="button" @click="external('https://github.com/settings/developers')">应用设置</button>
          </p>
        </template>
        <p v-else-if="kind === 'openai_codex'" class="callout">
          符合条件的请求会使用你在 ChatGPT 授权的套餐或余额。登录后可在 ChatGPT 设置中管理用量与访问权限。
        </p>
        <template v-else-if="kind === 'claude_agent'">
          <ClaudeSetup v-if="!catalog.available_but_off" />
          <p v-else class="callout">Claude Code 连接已在开发者模式中关闭。</p>
        </template>
        <p v-if="catalog.native && withAPIKey" class="hint">
          测试连接仅使用通用模型，可能产生费用。附加请求头仅用于非敏感信息。
        </p>
        <div v-if="result" :class="result.success ? 'callout' : 'failure'">{{ result.message }}</div>
        <div v-if="mediaEnabled" class="tools" aria-label="模型用途">
          <button
            type="button"
            :aria-pressed="modelKind === 'chat'"
            :class="{ primary: modelKind === 'chat' }"
            @click="selectKind('chat')"
          >
            通用模型 · {{ available.length }}
          </button>
          <button
            v-for="group in mediaKinds"
            :key="group"
            type="button"
            :aria-pressed="modelKind === group"
            :class="{ primary: modelKind === group }"
            @click="selectKind(group)"
          >
            {{ mediaLabels[group] }} · {{ media[group].available.length }}
          </button>
        </div>
        <div v-if="choices.length" class="stack">
          <div class="tools">
            <h3>选择模型 · {{ checked.length }}</h3>
            <div class="fill" />
            <input v-if="choices.length > 6" type="search" placeholder="筛选模型" v-model="filter" />
            <button type="button" @click="setAll(true)">全选</button>
            <button type="button" @click="setAll(false)">取消选择</button>
          </div>
          <div class="modelset">
            <label class="check" v-for="m in models" :key="m">
              <input type="checkbox" v-model="checked" :value="m" />
              <span>{{ edit?.model_info?.[m]?.name || m }}</span>
              <small v-if="edit?.model_info?.[m]?.name && edit.model_info[m].name !== m">{{ m }}</small>
            </label>
          </div>
        </div>
        <template v-if="activeMedia">
          <p class="hint">
            {{ choices.length ? '勾选并保存后，可在多媒体中下拉选择。' : '暂无可选模型，请读取模型或手动添加。' }}
            {{
              modelKind === 'image'
                ? '生图默认使用 /images/generations，本机 Magpie 的千问图像 3.0 Pro 优先使用百炼原生接口。'
                : '视频使用 /videos 接口。'
            }}
          </p>
          <label>
            手动添加{{ modelKind === 'image' ? '生图' : '视频' }}模型 ID
            <textarea v-model="activeMedia.manual" placeholder="每行一个" rows="2"></textarea>
          </label>
        </template>
        <label v-else-if="catalog.model_ids_editable && !isSubscription">
          手动添加模型 ID
          <textarea v-model="manual" placeholder="每行一个" rows="2"></textarea>
          <small v-if="kind === 'claude_agent'">填写以 claude- 开头的完整模型 ID。可用模型取决于登录账户。</small>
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
                <input
                  type="number"
                  min="1"
                  :max="kind === 'claude_agent' ? 128000 : undefined"
                  v-model.number="maxTokens"
                  placeholder="模型默认"
                />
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
              <template v-if="withAPIKey">
                <label class="check">
                  <input type="checkbox" v-model="usage" />
                  请求用量
                </label>
                <label class="check">
                  <input type="checkbox" v-model="serverTools" />
                  仅远程工具
                </label>
              </template>
              <label v-if="!catalog.local_account" class="check">
                <input type="checkbox" v-model="share" />
                共享给其他账户
              </label>
            </div>
          </div>
        </details>
      </form>
      <template #footer>
        <button :disabled="busy" @click="close">取消</button>
        <button
          class="primary"
          form="provider-form"
          :disabled="
            busy || !title.trim() || (kind === 'claude_agent' && !selected.length && !lines(manual).length)
          "
        >
          <Loader2 v-if="busy" class="spin" :size="14" />
          保存
        </button>
      </template>
    </Sheet>
    <Sheet v-if="welcome" title="已启用 ChatGPT 套餐" @close="welcome = false">
      <div class="stack">
        <p>在 BQTrain 中选择此账户的模型后，符合条件的请求会使用你的 ChatGPT 套餐或余额。</p>
        <div class="row">
          <button @click="external('https://chatgpt.com/settings/usage')">管理用量</button>
          <button class="primary" @click="welcome = false">知道了</button>
        </div>
      </div>
    </Sheet>
    <Sheet v-if="show === 'login'" title="账户授权" :busy="busy" @close="close">
      <div class="stack">
        <template v-if="!flow">
          <p>选择 {{ edit.display_name }} 的登录方式。</p>
          <div class="tools">
            <button class="primary" v-if="method === 'oauth'" @click="login('browser')" :disabled="busy">
              继续使用 ChatGPT 登录
            </button>
            <button v-if="method === 'github'" class="secondary" @click="login('device')" :disabled="busy">
              设备代码登录
            </button>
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
          <p class="callout">
            {{ suberror || flow.message || (flow.status === 'pending' ? '等待登录' : '正在核对授权') }}
          </p>
          <button
            v-if="['failed', 'expired', 'cancelled', 'error'].includes(flow.status)"
            class="secondary"
            @click="
              () => {
                flow = null
                suberror = ''
              }
            "
          >
            重新授权
          </button>
          <form
            v-if="flow.method === 'browser' && flow.status === 'pending'"
            class="row"
            @submit.prevent="completeLogin"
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
  max-height: min(225px, 36vh);
  overflow: auto;
  background: var(--soft);
  border-radius: 10px;
  padding: 12px 15px;
}
.modelset span {
  overflow-wrap: anywhere;
}
</style>
