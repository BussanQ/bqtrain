<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { Copy, Download, Share2 } from 'lucide-vue-next'
import { api, confirmAction, copy, notify, saveText } from '../api'
import { label, diagnostic } from '../words'
import { readLaunch, type LaunchPreferences } from './launch'

type Options = Record<string, unknown>
type Data = { settings: Options; link?: string; json?: string; omitted?: number; adjusted?: Options }
const props = defineProps<{ settings: () => Options; current: LaunchPreferences; locked: boolean }>()
const emit = defineEmits<{ apply: [settings: Options] }>()
const panel = ref<HTMLDetailsElement>()
const content = ref(''),
  preview = ref<Data>(),
  busy = ref(false),
  error = ref('')
let revision = 0
function clear() {
  revision++
  preview.value = undefined
  error.value = ''
}
watch(content, clear, { flush: 'sync' })
watch(() => props.current, clear, { deep: true, flush: 'sync' })
function reset() {
  clear()
  content.value = ''
  if (panel.value) panel.value.open = false
}
function shown(value: unknown) {
  if (value === '' || value === undefined || value === null) return label('默认')
  if (typeof value === 'boolean') return value ? label('开启') : label('关闭')
  return Array.isArray(value) ? value.join(', ') : String(value)
}
const changes = computed(() => {
  const info = preview.value
  if (!info) return []
  const target = readLaunch(info.settings)
  return Object.entries(info.settings).map(([id, value]) => {
    const key = (id === 'kv_cache_dtype' ? 'cache_type_kv' : id) as keyof LaunchPreferences
    const before = props.current[key]
    return { id, value: shown(value), before: shown(before), changed: shown(target[key]) !== shown(before) }
  })
})
async function request(action: 'share' | 'preview') {
  clear()
  const n = revision
  busy.value = true
  try {
    const payload = action === 'share' ? { settings: props.settings() } : { data: content.value.trim() }
    const result = await api<Data>('/api/settings/model-profile-transfer', { action, ...payload })
    if (n === revision) preview.value = result
  } catch (e) {
    if (n === revision) error.value = diagnostic(e instanceof Error ? e.message : String(e))
  } finally {
    busy.value = false
  }
}
async function pickFile(e: Event) {
  const input = e.target as HTMLInputElement
  const file = input.files?.[0]
  input.value = ''
  if (!file) return
  clear()
  if (file.size > 32768) {
    error.value = label('模型设置文件最大为 32 KiB。')
    return
  }
  const n = revision
  try {
    const text = await file.text()
    if (n === revision) {
      content.value = text
      await request('preview')
    }
  } catch {
    if (n === revision) error.value = label('无法读取模型设置文件。')
  }
}
async function apply() {
  const info = preview.value
  if (!info || info.link || props.locked || busy.value) return
  const n = revision
  if (
    !(await confirmAction(
      '使用导入参数替换加载表单。未分享的字段恢复默认值，本机路径、附加参数、模板和授权将清空。已保存的偏好与已加载模型不受影响。',
      '应用运行设置？'
    ))
  )
    return
  if (n !== revision || props.locked || !panel.value?.open) return
  emit('apply', info.settings)
  reset()
  notify('已更新加载表单。请核对后再保存或加载。', 'info')
}
</script>
<template>
  <details class="transfer" ref="panel" @toggle="!panel?.open && reset()">
    <summary>
      <Share2 :size="14" />
      分享或导入运行设置
    </summary>
    <fieldset :disabled="locked || busy">
      <p class="hint">
        只分享通用参数，不含模型名称、本机路径、密钥、聊天模板或额外启动参数。链接供粘贴到另一台设备的
        BQTrain，生成时不会对外发布。
      </p>
      <button type="button" class="secondary" @click="request('share')">生成设置链接</button>
      <textarea
        v-model="content"
        rows="2"
        maxlength="32768"
        aria-label="待导入的模型设置"
        placeholder="粘贴 BQTrain 设置链接或 JSON"
        :spellcheck="false"
      />
      <div class="wrap-row">
        <button type="button" class="secondary" :disabled="!content.trim()" @click="request('preview')">
          预览导入设置
        </button>
        <label class="file">
          读取设置文件
          <input type="file" accept=".json,application/json" @change="pickFile" />
        </label>
      </div>
      <div v-if="error" class="error-box" role="alert">{{ error }}</div>
      <template v-if="preview">
        <div v-if="preview.link" class="wrap-row">
          <input
            class="push"
            readonly
            aria-label="运行设置链接"
            :value="preview.link"
            @focus="($event.target as HTMLInputElement).select()"
          />
          <button class="secondary" type="button" @click="copy(preview.link)">
            <Copy :size="14" />
            复制设置链接
          </button>
          <button
            class="secondary"
            type="button"
            @click="saveText('bqtrain-model-settings.json', preview.json || '')"
          >
            <Download :size="14" />
            保存 JSON
          </button>
        </div>
        <p class="hint" v-if="preview.omitted">已排除的本机专用设置 · {{ preview.omitted }}</p>
        <p class="hint" v-if="preview.adjusted?.gpu_ids">
          设备编号不适用于本机，已恢复自动分配。原始编号为 {{ shown(preview.adjusted.gpu_ids) }}。
        </p>
        <div class="review">
          <div v-for="item of changes" :key="item.id" class="between">
            <code>{{ item.id }}</code>
            <span>
              <s v-if="!preview.link && item.changed">{{ item.before }}</s>
              {{ item.value }}
            </span>
          </div>
        </div>
        <button type="button" v-if="!preview.link" class="secondary" :disabled="!changes.length" @click="apply">
          应用到当前表单
        </button>
      </template>
    </fieldset>
  </details>
</template>
<style scoped>
.transfer {
  margin: 0 0 14px;
}
summary {
  cursor: pointer;
  font-weight: 550;
  font-size: 13px;
}
summary svg {
  vertical-align: middle;
}
fieldset {
  display: grid;
  gap: 10px;
  justify-items: start;
  margin: 6px 0 0;
  min-width: 0;
  border: 1px solid var(--border);
  padding: 12px;
  border-radius: 12px;
}
textarea,
.review,
.wrap-row {
  width: 100%;
  min-width: 0;
}
.file {
  position: relative;
  cursor: pointer;
  color: var(--accent);
  overflow: hidden;
}
.file:focus-within {
  outline: 2px solid var(--accent);
}
.file input {
  position: absolute;
  inset: 0;
  opacity: 0;
  cursor: pointer;
}
.review {
  max-height: 188px;
  overflow: auto;
  font-size: 12px;
  line-height: 1.8;
  overflow-wrap: anywhere;
}
s {
  color: var(--muted);
  margin-right: 8px;
}
</style>
