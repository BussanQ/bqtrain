<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { Bookmark, Trash2, ArrowUpFromLine, ArrowDownToLine } from 'lucide-vue-next'
import { api, notify, confirmAction, saveText } from '../api'
import { humanError } from './protocol'
import { mediaPath } from './media'
import type { useVisual } from './useVisual'

type Preset = { id: string; name: string; version: string; settings: Record<string, number | string | boolean> }
const props = defineProps<{ kind: 'image' | 'video'; visual: ReturnType<typeof useVisual> }>()
const entries = ref<Preset[]>([]),
  chosen = ref(''),
  name = ref(''),
  sharePrompt = ref(false)
const busy = ref(false),
  failure = ref('')
const url = mediaPath(props.kind) + '/presets'
const selected = computed(() => entries.value.find((p) => p.id === chosen.value))
const uploader = ref<HTMLInputElement>()
const common = ['width', 'height', 'steps', 'guidance', 'seed', 'preview'] as const
const image = ['sampler', 'schedule', 'workflow', 'batch', 'strength', 'hires', 'scale', 'denoise'] as const
const video = ['frames', 'fps'] as const
const fields = [...common, ...(props.kind === 'image' ? image : video)]
const advanced =
  props.kind === 'video'
    ? (['keep', 'sound', 'refSize', 'guidance2', 'flow', 'audioFlow'] as const)
    : (['localFill', 'maskBlur', 'padding', 'layers'] as const)
function values() {
  const v = props.visual
  return Object.fromEntries([
    ...fields.map((k) => [k, v[k]]),
    ...advanced.map((k) => [k, v.scene[k]]),
    ...(sharePrompt.value
      ? [
          ['prompt', v.prompt],
          ['negative', v.negative],
        ]
      : []),
  ])
}
function apply() {
  const row = selected.value
  if (!row) return
  const v = props.visual
  const data = row.settings
  for (const key of fields) {
    if (key in data) Object.assign(v, { [key]: data[key] })
    else if (['steps', 'guidance', 'height', 'width', 'frames', 'fps'].includes(key))
      Object.assign(v, { [key]: undefined })
    else if (key === 'schedule' || key === 'workflow') v[key] = ''
  }
  for (const key of advanced) {
    if (key in data || ['guidance2', 'flow', 'audioFlow'].includes(key))
      Object.assign(v.scene, { [key]: data[key] })
  }
  if (typeof data.prompt === 'string') v.prompt = data.prompt
  if (typeof data.negative === 'string') v.negative = data.negative
  name.value = row.name
  sharePrompt.value = typeof data.prompt === 'string' || typeof data.negative === 'string'
  notify('已应用「' + row.name + '」')
}
async function request(body?: Record<string, unknown>) {
  if (busy.value) return
  busy.value = true
  failure.value = ''
  try {
    const out = await api<{ items: Preset[]; id?: string }>(url, body)
    entries.value = out.items
    if (body) {
      chosen.value = body.remove ? '' : out.id || ''
      name.value = selected.value?.name || ''
      notify(body.remove ? '预设已移除' : '预设已保存')
    }
  } catch (e) {
    failure.value = humanError(e)
  } finally {
    busy.value = false
  }
}
async function update(remove = false) {
  const item = selected.value
  if (!item) return
  if (!(await confirmAction((remove ? '移除' : '使用当前参数更新') + '「' + item.name + '」？'))) return
  await request({ id: item.id, version: item.version, name: name.value, settings: values(), remove })
}
function exportFile() {
  const item = selected.value
  if (!item) return
  void saveText(
    'bqtrain-' + props.kind + '.json',
    JSON.stringify({ kind: props.kind, name: item.name, settings: item.settings }, null, 2)
  ).catch((e) => (failure.value = humanError(e)))
}
async function importFile() {
  const file = uploader.value?.files?.[0]
  if (!file) return
  uploader.value!.value = ''
  try {
    if (file.size > 100 * 1024) throw new Error('预设文件过大')
    const data = JSON.parse(await file.text())
    if (data.kind !== props.kind) throw new Error('预设类型与当前工作区不符')
    await request({ name: data.name, settings: data.settings })
  } catch (e) {
    failure.value = humanError(e)
  }
}
onMounted(() => void request())
</script>
<template>
  <details>
    <summary>
      <Bookmark :size="14" />
      生成预设{{ selected ? ' · ' + selected.name : '' }}
    </summary>
    <fieldset class="stack" :disabled="busy">
      <div class="row">
        <select aria-label="生成预设" v-model="chosen" @change="name = selected?.name || ''">
          <option value="">选择已保存的预设</option>
          <option v-for="item in entries" :key="item.id" :value="item.id">{{ item.name }}</option>
        </select>
        <button type="button" :disabled="!selected" class="secondary" @click="apply">应用</button>
        <button type="button" title="导出预设" :disabled="!selected" class="icon" @click="exportFile">
          <ArrowDownToLine :size="15" />
        </button>
        <input type="file" ref="uploader" hidden accept=".json" @change="importFile" />
        <button type="button" title="导入预设" class="icon" @click="uploader?.click()">
          <ArrowUpFromLine :size="15" />
        </button>
        <button type="button" title="移除预设" class="icon" :disabled="!selected" @click="update(true)">
          <Trash2 :size="15" />
        </button>
      </div>
      <div class="row">
        <input aria-label="预设名" v-model="name" placeholder="预设名" maxlength="60" />
        <button
          class="secondary"
          type="button"
          :disabled="!name.trim()"
          @click="request({ name, settings: values() })"
        >
          另存
        </button>
        <button type="button" class="secondary" :disabled="!name.trim() || !selected" @click="update()">
          更新
        </button>
      </div>
      <label class="row">
        <input type="checkbox" v-model="sharePrompt" />
        预设中包含正负提示词
      </label>
      <small>保存基础生成参数。模型、文件、适配器、连接和参考素材需单独选择。</small>
      <div class="failure" v-if="failure">
        {{ failure }}
        <button type="button" @click="request()">刷新</button>
      </div>
    </fieldset>
  </details>
</template>
<style scoped>
fieldset {
  padding: 0;
  border: 0;
  min-width: 0;
  font-size: 12px;
}
input:not([type]),
select {
  flex: 1;
  min-width: 0;
}
small {
  color: var(--muted);
  line-height: 1.6;
}
</style>
