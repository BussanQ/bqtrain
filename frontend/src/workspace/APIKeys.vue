<script setup lang="ts">
import { computed, onDeactivated, ref } from 'vue'
import { Copy, Eye, EyeOff, KeyRound, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, copy, confirmAction, engine, navigate, notify } from '../api'
import { date, useAction, useLoad } from './common'
import Sheet from './Sheet.vue'
import Blank from './Blank.vue'
const root = '/api/auth/api-keys',
  modelPath = '/api/settings/connection-models'
type Scope = 'inference' | 'inference_switch' | 'full'
type Key = {
  id: number
  name: string
  key_prefix: string
  expires_at?: string
  last_used_at?: string
  created_at: string
  is_active: boolean
  access: Scope
  purpose?: string
}
type ModelInfo = { connection: string; model: string }
const items = ref<Key[]>([]),
  models = ref<Record<string, ModelInfo>>({}),
  grants = ref<{ id: number; models: string[] }[]>([])
const accessLabels: Record<Scope, string> = {
  inference: '仅推理',
  inference_switch: '推理和切换模型',
  full: '完整 API 权限',
}
const modal = ref(''),
  selected = ref<Key>(),
  secret = ref(''),
  visible = ref(false),
  title = ref(''),
  days = ref<number | string>(30),
  scope = ref<Scope>('inference')
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [r, a] = await Promise.all([api(root), api(modelPath).catch(() => null)])
  items.value = r.api_keys
  grants.value = a?.keys || []
  models.value = a?.models || {}
})
const authorized = computed(() => grants.value.find((g) => g.id === selected.value?.id))
const endpoint = computed(() => (engine.value?.origin || '') + '/v1')
function close() {
  modal.value = secret.value = ''
  visible.value = false
}
onDeactivated(close)
function edit(k?: Key) {
  selected.value = k
  title.value = k?.name || ''
  days.value = 30
  scope.value = k?.access || 'inference'
  modal.value = 'edit'
}
function save() {
  perform(async () => {
    const k = selected.value
    const body = { name: title.value.trim(), access: scope.value }
    if (
      scope.value === 'full' &&
      k?.access !== 'full' &&
      !(await confirmAction('完整权限可访问管理和写入接口。仅授予可信的客户端，确定继续？'))
    )
      return
    if (k) {
      await api(root + '/' + k.id, body, 'PATCH')
      notify('密钥已更新')
      close()
    } else {
      const created = await api(root, { ...body, expires_in_days: days.value ? Number(days.value) : null })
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
function consent(model: string) {
  perform(async () => {
    if (!selected.value) return
    const enabled = !authorized.value?.models.includes(model)
    if (
      enabled &&
      !(await confirmAction(
        '允许此密钥使用 ' +
          models.value[model].connection +
          ' 的 ' +
          models.value[model].model +
          '？调用可能产生费用。'
      ))
    )
      return
    await api(modelPath, { key_id: selected.value.id, model, enabled }, 'PATCH')
    await reload()
  })
}
</script>
<template>
  <div class="stack">
    <div class="panel stack">
      <div class="between">
        <h2>OpenAI 兼容接口</h2>
        <button class="secondary" @click="navigate('requests')">API 监控</button>
      </div>
      <div>
        <p class="hint">Base URL</p>
        <div class="between subtle">
          <span class="mono">{{ endpoint }}</span>
          <button class="icon" title="复制地址" @click="copy(endpoint)"><Copy :size="15" /></button>
        </div>
      </div>
      <p v-if="!engine?.config.remote && !engine?.config.port" class="hint">
        当前使用动态端口，重启服务后地址可能改变。固定端口可在
        <button class="flat-btn" @click="navigate('runtime')">运行环境</button>
        中设置。
      </p>
      <details>
        <summary>请求示例</summary>
        <pre class="code">
curl "{{ endpoint }}/models" \
  -H "Authorization: Bearer $BQTRAIN_API_KEY"</pre>
        <p class="hint">先取得模型 ID，再使用 /chat/completions 发送消息。将密钥保存在客户端环境变量中。</p>
      </details>
      <div class="end">
        <button class="secondary" @click="navigate('settings', { tab: 'inference' })">自动切换与模型别名</button>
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
            <span class="badge">{{ accessLabels[k.access] }}</span>
            <span class="badge danger" v-if="!k.is_active">已失效</span>
          </div>
          <div class="mono hint">{{ k.key_prefix }}…</div>
          <p class="hint">
            上次使用 {{ date(k.last_used_at) }} ·
            {{ k.expires_at ? '到期 ' + new Date(k.expires_at).toLocaleDateString() : '长期有效' }}
          </p>
        </div>
        <div class="row">
          <button
            class="secondary"
            v-if="grants.some((g) => g.id === k.id) && Object.keys(models).length"
            @click="
              () => {
                selected = k
                modal = 'models'
              }
            "
          >
            授权模型
          </button>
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
        <label>
          访问权限
          <select v-model="scope">
            <option v-for="(n, k) in accessLabels" :value="k">{{ n }}</option>
          </select>
        </label>
        <label v-if="!selected">
          有效天数
          <input type="number" min="1" max="36500" v-model.number="days" placeholder="留空表示永不过期" />
        </label>
        <p class="hint">仅推理权限适用于对话、文本补全、嵌入与列出模型。</p>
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
    <Sheet v-if="modal === 'models'" title="授权使用已连接模型" :busy="busy" @close="close">
      <div class="list">
        <div class="between" v-for="(x, key) in models">
          <div class="col fill">
            <b>{{ x.connection }} · {{ x.model }}</b>
            <span class="mono hint">{{ key }}</span>
          </div>
          <label class="check">
            <input
              type="checkbox"
              :checked="authorized?.models.includes(String(key))"
              :disabled="busy"
              @click.prevent="consent(String(key))"
            />
            允许调用
          </label>
        </div>
      </div>
    </Sheet>
  </div>
</template>
