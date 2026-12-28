<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, ref } from 'vue'
import { Archive, LoaderCircle, RotateCw, Save, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, notify } from '../api'
import { type Json, type MediaInfo, type TrainForm } from './config'
import { mediaParams, useMediaParams } from './media'
import { enc, message } from './session'

interface Recipe {
  name: string
  params: Json
}
interface Saved {
  activePreset: string
  currentParams: Json
  customPresets: Recipe[]
  saved: boolean
}
const props = defineProps<{ form: TrainForm; info?: MediaInfo }>()
const source = '/api/settings/generation-presets/training'
const saved = ref<Saved>()
const open = ref(false)
const choice = ref('')
const name = ref('')
const error = ref('')
const busy = ref(false)
const current = computed(() => saved.value?.customPresets.find((r) => r.name === choice.value))
const family = computed(() => props.info?.families.find((c) => c.name === props.form.media.model_family))
const params = computed(() => mediaParams(props.form, family.value))
const selectable = computed(
  () => current.value?.params || (saved.value?.saved && !choice.value ? saved.value.currentParams : undefined)
)
async function refresh() {
  busy.value = true
  error.value = ''
  try {
    saved.value = await api<Saved>(source)
    if (!current.value) choice.value = ''
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
function toggle() {
  open.value = !open.value
  if (open.value && !saved.value) void refresh()
}
async function apply() {
  const selection = selectable.value
  if (!selection || !props.info) return
  if (!(await confirmAction('将更新模型和训练参数，保留当前素材、提示词及输出位置。', '使用媒体预设？'))) return
  useMediaParams(props.form, selection, props.info.families)
  name.value = choice.value
  notify('已应用媒体预设')
}
async function save(custom: boolean) {
  const label = custom ? name.value.trim() : choice.value || 'Default'
  if (custom && (!label || label === 'Default')) {
    error.value = '请使用其他名称，Default 为保留名称。'
    return
  }
  const exists = custom && saved.value?.customPresets.some((r) => r.name === label)
  if (
    !(await confirmAction(
      '将当前模型与训练参数写入 BQTrain。适配器名称、素材、令牌与输出位置均不会保存。',
      custom ? (exists ? '覆盖同名预设？' : '保存自定义预设？') : '保存为当前媒体参数？'
    ))
  )
    return
  busy.value = true
  error.value = ''
  try {
    await api(
      source + (custom ? '/custom' : ''),
      custom ? { name: label, params: params.value } : { activePreset: label, currentParams: params.value },
      'PUT'
    )
    choice.value = custom ? label : ''
    await refresh()
    notify('媒体预设已保存')
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
async function remove() {
  const label = choice.value
  if (!label || !(await confirmAction('将删除 BQTrain 中的「' + label + '」预设。', '删除媒体预设？'))) return
  busy.value = true
  error.value = ''
  try {
    await api(source + '/custom?name=' + enc(label), undefined, 'DELETE')
    name.value = ''
    choice.value = ''
    await refresh()
    notify('媒体预设已删除')
  } catch (e) {
    error.value = message(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="ft-column ft-detail">
    <div class="ft-split">
      <button class="ft-link" :aria-expanded="open" @click="toggle">
        <Archive :size="15" />
        BQTrain 媒体预设
      </button>
      <button v-if="open" class="icon" title="刷新预设" :disabled="busy" @click="refresh">
        <component :is="busy ? LoaderCircle : RotateCw" :class="{ 'ft-spin': busy }" :size="15" />
      </button>
    </div>
    <template v-if="open">
      <p v-if="error" class="ft-error">{{ translateUI(error) }}</p>
      <template v-if="saved">
        <p class="ft-note">此处仅同步 BQTrain 支持的模型与训练参数。完整配置可在页面上方的「训练预设」中保存。</p>
        <div class="ft-row">
          <select v-model="choice" aria-label="BQTrain 媒体预设" :disabled="busy" @change="name = choice">
            <option value="">{{ saved.saved ? '当前参数 · ' + saved.activePreset : '未保存当前参数' }}</option>
            <option v-for="item in saved.customPresets" :key="item.name" :value="item.name">
              {{ item.name }}
            </option>
          </select>
          <button class="secondary" :disabled="busy || !selectable || !info" @click="apply">应用</button>
          <button class="icon danger" title="删除媒体预设" :disabled="busy || !current" @click="remove">
            <Trash2 :size="15" />
          </button>
        </div>
        <div class="ft-row">
          <input v-model.trim="name" maxlength="80" placeholder="自定义预设名" aria-label="媒体预设名" />
          <button class="secondary" :disabled="busy || !name" @click="save(true)">
            <Save :size="14" />
            保存预设
          </button>
          <button class="secondary" :disabled="busy" @click="save(false)">保存当前参数</button>
        </div>
      </template>
    </template>
  </div>
</template>
