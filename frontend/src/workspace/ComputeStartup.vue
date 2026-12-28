<script setup lang="ts">
import { computed, ref, onBeforeUnmount } from 'vue'
import { api, confirmAction, notify } from '../api'
import { label } from '../language'
import { date, useAction, useLoad } from './common'

const modules = [
  ['hardware', '硬件检测', '检查 PyTorch 和本机可用的计算设备。'],
  ['text', '文本模型', '准备 Transformers 的文本模型和分词器依赖。'],
  ['datasets', '数据集准备', '准备数据集预览和处理依赖。'],
  ['media', '图像和视频模型', '准备 Diffusers 管线依赖。'],
  ['quantization', '图像量化预检查', '检查图像管线的 bitsandbytes 支持。'],
] as const
type Key = (typeof modules)[number][0] | 'helper'
type Options = Record<Key, boolean>
type State = {
  settings: Options
  running: boolean
  configured: boolean
  status?: Partial<Record<Key, string>>
  finished: number
  warm_disabled: boolean
  helper_disabled: boolean
  helper_ready: boolean
  helper_id: string
  helper_variant: string
}
const endpoint = '/api/settings/startup-compute'
const progress: Record<string, string> = {
  waiting: '排队中',
  running: '正在准备',
  ready: '就绪',
  missing: '缺少依赖',
  failed: '未完成',
  cancelled: '已取消',
}
const state = ref<State>(),
  draft = ref<Options>()
const { busy, perform } = useAction()
const required = (key: Key) =>
  key === 'hardware'
    ? !!(draft.value?.text || draft.value?.media || draft.value?.quantization)
    : key === 'media' && !!draft.value?.quantization
const changed = computed(() => JSON.stringify(state.value?.settings) !== JSON.stringify(draft.value))
const active = computed(
  () =>
    state.value &&
    draft.value &&
    ((!state.value.warm_disabled && modules.some(([k]) => draft.value![k])) ||
      (!state.value.helper_disabled && draft.value.helper))
)
const { error, reload } = useLoad(async () => update(await api(endpoint)))
let poll = 0,
  closed = false
function update(data: State, restore = false) {
  if (closed) return
  if (!draft.value || restore) draft.value = { ...data.settings }
  state.value = data
  window.clearTimeout(poll)
  if (data.running) poll = window.setTimeout(() => reload(), 1200)
}
onBeforeUnmount(() => {
  closed = true
  window.clearTimeout(poll)
})
function save() {
  perform(async () => {
    if (!draft.value || !state.value) return
    const confirm = draft.value.helper && !state.value.settings.helper
    if (confirm && !(await approve())) return
    update(await api(endpoint, { ...draft.value, confirm_download: confirm }, 'PUT'), true)
    notify('已保存启动准备选项')
  })
}
function approve() {
  return confirmAction('从已配置的模型源下载 Qwen3-0.6B Q4_K_M，约 397 MB。辅助推理在本机运行。', '缓存辅助模型？')
}
function run(action: 'prepare' | 'cancel' | 'helper') {
  perform(async () => {
    if (action === 'helper' && !(await approve())) return
    update(await api(endpoint, { action, confirm_download: action === 'helper' }, 'POST'))
  })
}
</script>
<template>
  <section class="panel stack compute-startup">
    <div class="between">
      <h2>启动准备</h2>
      <button :disabled="busy" @click="reload()">刷新</button>
    </div>
    <p v-if="error" class="failure">{{ error }}</p>
    <template v-if="state && draft">
      <p class="hint">
        服务下次启动时，在后台离线导入选定的计算库并检查依赖。准备过程会暂时占用内存，完成后释放。也可以保存后立即准备。
      </p>
      <p class="hint" v-if="state.warm_disabled">服务环境已禁用启动预热。</p>
      <p class="hint" v-else-if="!state.configured">尚未安装训练环境。配置 Python 后可准备计算库。</p>
      <div v-for="[k, name, description] in modules" class="between">
        <div class="fill">
          <label class="row">
            <input
              type="checkbox"
              :checked="required(k) || draft[k]"
              :disabled="required(k) || state.warm_disabled || busy"
              @change="draft[k] = ($event.target as HTMLInputElement).checked"
            />
            {{ label(name) }}
          </label>
          <p class="hint">
            {{ label(description) }}
            <span v-if="required(k)">其他选项依赖此项。</span>
          </p>
        </div>
        <span class="badge" v-if="state.status?.[k]">{{ label(progress[state.status[k]!] || '未完成') }}</span>
      </div>
      <h3>AI 辅助模型</h3>
      <div class="between">
        <label class="row">
          <input type="checkbox" v-model="draft.helper" :disabled="busy || state.helper_disabled" />
          启动时预缓存辅助模型
        </label>
        <span class="badge" v-if="state.status?.helper">
          {{ label(progress[state.status.helper] || '未完成') }}
        </span>
      </div>
      <p class="hint" v-if="state.helper_disabled">服务环境已禁用辅助模型。</p>
      <template v-else>
        <p class="hint">用于推断训练数据的列角色。没有已加载的聊天模型时，由 llama.cpp 在 CPU 上独立运行。</p>
        <div class="between">
          <code>{{ state.helper_id }} · {{ state.helper_variant }}</code>
          <span v-if="state.helper_ready" class="badge">已缓存</span>
          <button v-else @click="run('helper')" :disabled="busy || state.running">立即缓存</button>
        </div>
      </template>
      <p v-if="state.finished" class="hint">上次完成 {{ date(state.finished, true) }}</p>
      <div class="end">
        <button v-if="state.running" :disabled="busy" @click="run('cancel')">取消准备</button>
        <button v-else :disabled="busy || changed || !active" @click="run('prepare')">立即准备</button>
        <button class="primary" :disabled="busy || !changed" @click="save">保存启动选项</button>
      </div>
    </template>
  </section>
</template>
