<script setup lang="ts">
import { computed, ref } from 'vue'
import { Monitor, RefreshCw, ShieldCheck, OctagonX } from 'lucide-vue-next'
import { api, confirmAction, notify, navigate } from '../api'
import { useLoad, useAction } from './common'
import { modelRequestID, type ComputerGrant } from '../chat/protocol'
import type { Chat } from '../chat/useChat'
type Options = { enabled: boolean; coordinates: 'auto' | 'grid' | 'pixels'; allowed: string[]; blocked: string[] }
type Status = {
  settings: Options
  permissions: { available: boolean; screen: boolean; input: boolean; reason: string }
  tools: boolean
  stopped: boolean
  active: boolean
}
type Target = { app: string; name: string; title: string; pid: number; id: number; width: number; height: number }
const { chat } = defineProps<{ chat?: Chat }>()
const emit = defineEmits<{ close: [] }>()
const status = ref<Status>(),
  options = ref<Options>()
const allowed = ref(''),
  blocked = ref(''),
  input = ref(false)
const windows = ref<Target[]>(),
  selected = ref<number>()
const target = computed(() => windows.value?.find((w) => w.id === selected.value))
const model = computed(() => chat?.primary.model)
const reason = computed(() => {
  if (
    !chat ||
    !chat.idle ||
    chat.projectGrant ||
    chat.compare ||
    chat.cast ||
    chat.temporary ||
    chat.research ||
    chat.editing
  )
    return '请在单模型普通对话中选择窗口。'
  const m = model.value
  if (!m) return '请先选择支持视觉和工具的模型。'
  if (m.provider)
    return m.provider.remote_tools_only || !['chat_completions', 'responses'].includes(m.provider.api_type)
      ? '该提供商不支持本机工具。'
      : ''
  if (!chat.models.loaded(m) || !m.capabilities?.tools || !m.capabilities?.vision)
    return '请先加载同时支持视觉和工具调用的本机模型。'
  return ''
})
const { busy, perform } = useAction()
const prefix = '/api/computer/'
function sync(info: Status) {
  status.value = info
  options.value = { ...info.settings }
  allowed.value = info.settings.allowed.join('\n')
  blocked.value = info.settings.blocked.join('\n')
  windows.value = undefined
  selected.value = undefined
  input.value = false
}
const { loading, error, reload } = useLoad(async () => sync(await api<Status>(prefix + 'status')))
function lines(s: string) {
  return [
    ...new Set(
      s
        .split('\n')
        .map((v) => v.trim())
        .filter(Boolean)
    ),
  ]
}
function save() {
  void perform(async () => {
    if (!options.value || !status.value) return
    const opts = { ...options.value, allowed: lines(allowed.value), blocked: lines(blocked.value) }
    const trustChange =
      opts.enabled &&
      (!status.value.settings.enabled || opts.allowed.some((a) => !status.value?.settings.allowed.includes(a)))
    if (
      trustChange &&
      !(await confirmAction(
        '启用后仍需手动选择窗口。受信任应用在本机模型自动审批模式下可免确认截图。每次输入仍需单独确认。保存设置？'
      ))
    )
      return
    sync(await api<Status>(prefix + 'settings', { ...opts, confirmed: true }, 'PUT'))
    chat?.revokeWindow()
    notify('电脑操作设置已保存，此前的窗口授权已撤销。')
  })
}
function request(kind: string) {
  void perform(async () => {
    if (
      kind === 'resume' &&
      !(await confirmAction('确认鼠标已移出屏幕角落，解除停止状态？之前的授权会保持失效。'))
    )
      return
    if (kind === 'stop') {
      await api(prefix + 'stop', {})
      await reload()
    } else if (kind === 'resume') sync(await api(prefix + 'resume', { confirmed: true }))
    else sync(await api(prefix + 'permission', { permission: kind }))
  })
}
function listWindows() {
  void perform(async () => {
    windows.value = undefined
    selected.value = undefined
    windows.value = (await api<{ windows: Target[] }>(prefix + 'windows', {})).windows
  })
}
function grant() {
  void perform(async () => {
    const w = target.value,
      m = model.value
    if (!chat || reason.value || !w || !m) return
    const provider = m.provider
    const access = input.value
    const label = (provider ? '外部提供商「' + provider.display_name + '」的' : '本机') + '模型「' + m.name + '」'
    if (
      !(await confirmAction(
        '允许' +
          label +
          '在下一轮查看「' +
          w.name +
          ' · ' +
          (w.title || w.id) +
          '」的截图？' +
          (access ? ' 每次鼠标、键盘操作都需另行确认。' : ' 仅允许查看。') +
          ' 请先关闭窗口中的敏感内容。'
      ))
    )
      return
    const thread = await chat.documentThread('窗口协作')
    if (!thread || reason.value || m !== model.value || w !== target.value)
      throw new Error('对话或窗口已变化，请重新选择。')
    const response = await api<ComputerGrant>(prefix + 'grant', {
      thread: thread.id,
      id: w.id,
      pid: w.pid,
      app: w.app,
      confirmed: true,
      input: access,
      model: modelRequestID(m),
      provider: provider?.id,
      version: provider?.updated_at,
    })
    if (reason.value || m !== model.value || thread.id !== chat.primary.thread?.id) {
      await api(prefix + 'grant', { token: response.token }, 'DELETE')
      return
    }
    chat.authorizeWindow(response)
    emit('close')
  })
}
</script>
<template>
  <div class="stack computer">
    <div class="between">
      <h2 v-if="!chat">电脑操作</h2>
      <b v-else class="row">
        <Monitor :size="17" />
        仅下一轮对话
      </b>
      <button class="icon" title="刷新权限" :disabled="busy || loading" @click="reload">
        <RefreshCw :size="16" :class="{ spin: loading }" />
      </button>
    </div>
    <div v-if="error" class="failure">{{ error }}</div>
    <template v-if="status && options">
      <section class="panel stack">
        <div v-if="status.active" class="between">
          <b>窗口操作运行中</b>
          <button class="danger" @click="request('stop')">
            <OctagonX :size="15" />
            紧急停止
          </button>
        </div>
        <div v-else-if="status.stopped" class="between">
          <b>已紧急停止</b>
          <button class="secondary" @click="request('resume')">解除停止</button>
        </div>
        <p>
          选择一个应用窗口，截图只交给本轮模型。选择外部提供商时，图片会离开本机。请避开密码、支付和其他敏感信息。
        </p>
        <p class="hint">
          授权在 5 分钟内有效，单轮最多持续 10
          分钟。将鼠标移至屏幕角落或点击紧急停止即可撤销。窗口截图不会存入对话，操作参数和模型回复会保存在历史中。
        </p>
        <p v-if="!status.tools" class="hint">
          需先在运行环境中启用本机工具。
          <button @click="navigate('runtime')">打开运行环境</button>
        </p>
        <p v-if="!status.permissions.available" class="hint">
          {{ status.permissions.reason || '系统暂不支持此功能。' }}
        </p>
        <template v-else>
          <div class="tools">
            <span class="badge" v-if="status.permissions.screen">允许窗口截图</span>
            <button v-else class="secondary" :disabled="busy" @click="request('screen')">申请屏幕录制权限</button>
            <span class="badge" v-if="status.permissions.input">允许辅助操作</span>
            <button v-else class="secondary" :disabled="busy" @click="request('input')">申请辅助功能权限</button>
          </div>
          <p class="hint" v-if="!status.permissions.screen || !status.permissions.input">
            按系统提示授权后，请刷新权限。部分系统需要重新打开应用。
          </p>
        </template>
        <label class="row">
          <input type="checkbox" v-model="options.enabled" :disabled="!status.tools && !options.enabled" />
          启用单窗口操作
        </label>
        <details :open="!chat">
          <summary>坐标与应用权限</summary>
          <div class="stack">
            <label>
              坐标单位
              <select v-model="options.coordinates">
                <option value="auto">自动选择（Qwen、Gemini 使用归一化坐标）</option>
                <option value="pixels">截图像素</option>
                <option value="grid">0 至 1000 归一化坐标</option>
              </select>
            </label>
            <label>
              信任应用标识，每行一个
              <textarea v-model="allowed" placeholder="默认每次询问" rows="2" />
            </label>
            <p class="hint">
              仅本机模型使用自动审批时生效。只允许跳过所选窗口的截图确认，终端等敏感应用仍会询问。
            </p>
            <label>
              禁止应用标识或名称，每行一个
              <textarea v-model="blocked" rows="2" />
            </label>
            <p class="hint">禁止列表优先。应用标识可在聊天的窗口列表中查看。</p>
          </div>
        </details>
        <div class="tools"><button class="secondary" :disabled="busy" @click="save">保存设置</button></div>
      </section>
      <section v-if="chat" class="panel stack">
        <p v-if="reason" class="hint">{{ reason }}</p>
        <p v-else-if="!status.settings.enabled || !options.enabled" class="hint">请先启用单窗口操作并保存。</p>
        <template v-else-if="!status.stopped && !status.active && status.permissions.screen && status.tools">
          <div class="between">
            <b>{{ model?.provider?.display_name || '本机' }} · {{ model?.name }}</b>
            <button class="secondary" :disabled="busy" @click="listWindows">
              {{ windows ? '刷新窗口' : '列出可见窗口' }}
            </button>
          </div>
          <div class="targets" v-if="windows">
            <p class="hint" v-if="!windows.length">未发现可用窗口，请检查权限和禁止列表。</p>
            <label v-for="w of windows" :key="w.id" class="row">
              <input type="radio" v-model="selected" :value="w.id" name="control-window" />
              <span>
                <b>{{ w.name }}</b>
                {{ w.title }}
                <br />
                <small class="hint">{{ w.app }} · {{ w.width }} × {{ w.height }}</small>
              </span>
            </label>
          </div>
          <label class="row">
            <input type="checkbox" v-model="input" :disabled="!status.permissions.input" />
            允许逐次审批鼠标和键盘操作
          </label>
          <p class="hint">本轮暂停其他工具和知识库检索。发送纯文字描述你要完成的操作。</p>
          <button class="primary" :disabled="busy || !target" @click="grant">
            <ShieldCheck :size="16" />
            授权此窗口
          </button>
        </template>
      </section>
    </template>
  </div>
</template>
<style scoped>
.computer .targets {
  max-height: 240px;
  overflow: auto;
}
.targets label {
  padding: 8px;
  border-radius: 8px;
  cursor: pointer;
  overflow-wrap: anywhere;
}
.targets label:has(input:checked) {
  background: var(--hover);
}
.computer p {
  line-height: 1.65;
  margin: 0;
}
.computer details summary {
  cursor: pointer;
}
.computer details .stack {
  margin-top: 12px;
}
.computer input[type='checkbox'],
.computer input[type='radio'] {
  flex: none;
}
.computer textarea,
.computer select {
  display: block;
  width: 100%;
  margin-top: 6px;
}
</style>
