<script setup lang="ts">
import { label as translateUI } from '../words'
import { dayOnly } from '../formatting.ts'
import { onDeactivated, ref } from 'vue'
import { Copy, Eye, EyeOff, KeyRound, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, copy, confirmAction, navigate, notify } from '../api'
import { date, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
import Blank from './Blank.vue'
import { user, browserMode } from '../web'
const ownKeys = user.value?.owner === false
const root = ownKeys ? '/api/auth/member-keys' : '/api/auth/api-keys'
type Scope = 'inference' | 'full'
type Key = {
  id: number
  name: string
  key_prefix: string
  expires_at?: string
  last_used_at?: string
  created_at: string
  is_active: boolean
  access: Scope
  models: string[]
  member_id?: string
  member_name?: string
}
const items = ref<Key[]>([])
const members = ref<{ id: string; name: string; active: boolean; models: string[] }[]>([])
const memberID = ref('')
const endpoint = ref('')
const loadedModels = ref<string[]>([])
const grantModels = ref<string[]>([])
const limited = ref(false)
const accessLabels = { inference: '仅推理', full: '完整工具权限' }
const modal = ref(''),
  selected = ref<Key>(),
  secret = ref(''),
  visible = ref(false),
  title = ref(''),
  days = ref<number | string>(30),
  scope = ref<Scope>('inference')
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const data = await api(root)
  items.value = data.api_keys
  members.value = data.accounts
  endpoint.value = browserMode ? location.origin + '/v1' : data.endpoint
  loadedModels.value = data.models
})
function close() {
  modal.value = secret.value = ''
  visible.value = false
}
onDeactivated(close)
function edit(k?: Key) {
  selected.value = k
  memberID.value = k?.member_id || ''
  title.value = k?.name || ''
  grantModels.value = [...(k?.models || [])]
  limited.value = grantModels.value.length > 0
  days.value = 30
  scope.value = k?.access || 'inference'
  modal.value = 'edit'
}
function save() {
  perform(async () => {
    const k = selected.value
    if (limited.value && !grantModels.value.length) throw new Error('请勾选此密钥可用的模型')
    if (
      scope.value === 'full' &&
      !(await confirmAction(
        '此密钥能使用全部已授权模型及已发布的 MCP 工具，包括下载、训练、导出和取消任务。请仅交给受信任的客户端。',
        '授予完整工具权限？'
      ))
    )
      return
    const body = {
      name: title.value.trim(),
      access: scope.value,
      confirm_full: scope.value === 'full',
      models: limited.value ? grantModels.value : [],
    }
    if (k) {
      await api(root + '/' + k.id, body, 'PATCH')
      notify('密钥已更新')
      close()
    } else {
      const created = await api(root, {
        ...body,
        member_id: memberID.value,
        expires_in_days: days.value ? Number(days.value) : null,
      })
      secret.value = created.key
      modal.value = 'secret'
    }
    await reload()
  })
}
function revoke(k: Key) {
  perform(async () => {
    if (!(await confirmAction('撤销密钥「' + k.name + '」？使用它的应用将失去访问权限。'))) return
    await api(root + '/' + k.id, undefined, 'DELETE')
    await reload()
    notify('已撤销密钥')
  })
}
</script>
<template>
  <div class="stack">
    <div class="panel stack">
      <div class="between">
        <h2>OpenAI 兼容接口</h2>
        <button v-if="!ownKeys" class="secondary" @click="navigate('requests')">API 监控</button>
      </div>
      <div>
        <p class="hint">Base URL</p>
        <div class="between subtle">
          <span class="mono">{{ endpoint || '本机 API 未开启' }}</span>
          <button class="icon" title="复制地址" :disabled="!endpoint" @click="copy(endpoint)">
            <Copy :size="15" />
          </button>
        </div>
      </div>
      <p v-if="browserMode" class="hint">
        网页地址的 /v1 接口要求 Bearer 密钥。{{
          ownKeys ? '此账号只能为授权模型签发推理密钥。' : '请在可信网络或 HTTPS 连接使用。'
        }}
      </p>
      <p v-else class="hint">
        密钥默认只允许推理。完整工具权限还需要在「网络与工具」中逐项发布。可在
        <button class="flat-btn" @click="navigate('settings', { tab: 'inference' })">推理与资源</button>
        开启或关闭回环 API，设置监听端口。关闭接口后，已创建的长期密钥仍保留，可在此撤销。
      </p>
      <details v-if="endpoint">
        <summary>请求示例</summary>
        <pre class="code">
curl "{{ endpoint }}/models" \
  -H "Authorization: Bearer $BQTRAIN_API_KEY"</pre>
        <p class="hint">先取得模型 ID，再使用 /chat/completions 发送消息。将密钥保存在客户端环境变量中。</p>
      </details>
      <div class="end">
        <button class="secondary" @click="navigate('settings', { tab: 'inference' })">推理与资源</button>
      </div>
    </div>
    <div class="between">
      <h2>API 密钥</h2>
      <div class="row">
        <button class="icon" title="刷新" @click="reload">
          <RefreshCw :size="15" :class="{ spin: loading }" />
        </button>
        <button class="primary" @click="edit()">
          <Plus :size="15" />
          创建密钥
        </button>
      </div>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <div class="panel list" v-else-if="items.length">
      <div class="between" v-for="k in items" :key="k.id">
        <div class="fill col">
          <div class="row">
            <b class="truncate">{{ k.name }}</b>
            <span class="badge">{{ translateUI(accessLabels[k.access]) }}</span>
            <span class="badge" v-if="k.member_name">{{ k.member_name }}</span>
            <span class="badge danger" v-if="!k.is_active">已失效</span>
          </div>
          <div class="mono hint">{{ k.key_prefix }}…</div>
          <p class="hint">
            {{ k.models.length ? k.models.join('、') : k.member_id ? '沿用成员权限' : '所有已加载模型' }} ·
            上次使用 {{ date(k.last_used_at) }} ·
            {{ k.expires_at ? '到期 ' + dayOnly(k.expires_at) : '长期有效' }}
          </p>
        </div>
        <div class="row">
          <button class="icon" v-if="k.is_active" @click="edit(k)" title="编辑密钥"><Pencil :size="15" /></button>
          <button class="icon danger" :disabled="busy" @click="revoke(k)" title="撤销密钥">
            <Trash2 :size="15" />
          </button>
        </div>
      </div>
    </div>
    <Blank
      v-else
      title="还没有 API 密钥"
      :icon="KeyRound"
      :loading="loading"
      info="为每个外部客户端单独创建密钥，按需选择权限与有效期。"
    />
    <Sheet v-if="modal === 'edit'" :title="selected ? '编辑密钥' : '创建 API 密钥'" :busy="busy" @close="close">
      <form id="key-create" class="stack" @submit.prevent="save">
        <label>
          密钥名称
          <input required autofocus maxlength="128" v-model.trim="title" placeholder="例如 本机编辑器" />
        </label>
        <label v-if="members.length">
          所属成员
          <select v-model="memberID" :disabled="!!selected" @change="scope = 'inference'">
            <option value="">独立密钥</option>
            <option v-for="member in members" :key="member.id" :value="member.id" :disabled="!member.active">
              {{ member.name }}{{ member.active ? '' : ' · 已停用' }}
            </option>
          </select>
        </label>
        <p v-if="memberID" class="hint">仅对该成员已获授权的模型有效。要更换所属成员，请撤销并重新创建密钥。</p>
        <label>
          访问权限
          <select v-model="scope" :disabled="ownKeys || !!memberID" @change="limited = false">
            <option v-for="(n, k) in accessLabels" :value="k">{{ n }}</option>
          </select>
        </label>
        <label v-if="!selected">
          有效天数
          <input type="number" min="1" max="3650" v-model.number="days" placeholder="留空表示永不过期" />
        </label>
        <label class="row">
          <input type="checkbox" :disabled="scope === 'full'" v-model="limited" />
          只允许访问指定模型
        </label>
        <div v-if="limited" class="stack">
          <p v-if="!loadedModels.length" class="hint">请先在模型库加载所需模型，再刷新本页。</p>
          <label class="row" v-for="model in new Set([...loadedModels, ...grantModels])" :key="model">
            <input type="checkbox" v-model="grantModels" :value="model" />
            <span class="mono truncate">{{ model }}</span>
          </label>
        </div>
        <p class="hint">
          推理权限支持列出模型、对话、嵌入和已开放的结构化决策。完整工具权限仅适用于不限制模型的独立密钥。
        </p>
      </form>
      <template #footer>
        <button class="secondary" @click="close">取消</button>
        <button class="primary" form="key-create" :disabled="busy || !title">
          {{ selected ? '保存' : '创建' }}
        </button>
      </template>
    </Sheet>
    <Sheet v-if="modal === 'secret'" title="密钥已创建" @close="close">
      <div class="stack">
        <p class="callout">完整密钥仅显示一次，请立即复制并妥善保管。</p>
        <div class="row">
          <input :value="secret" autocomplete="off" :type="visible ? 'text' : 'password'" readonly />
          <button class="icon" title="切换可见性" @click="visible = !visible">
            <EyeOff v-if="visible" :size="16" />
            <Eye v-else :size="16" />
          </button>
          <button class="secondary" @click="copy(secret)">复制密钥</button>
        </div>
      </div>
      <template #footer><button class="primary" @click="close">完成</button></template>
    </Sheet>
  </div>
</template>
