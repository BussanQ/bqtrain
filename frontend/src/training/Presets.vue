<script setup lang="ts">
import { accountKey } from '../web'
import { computed, ref } from 'vue'
import { Copy, Download, FileJson, Plus, Save, Trash2, Upload, X } from 'lucide-vue-next'
import { api, alertError, confirmAction, copy, notify, saveText } from '../api'
import { type TrainForm, type Json, hydrate, parseObject, trainPayload } from './config'

const props = defineProps<{ form: TrainForm }>()
const emit = defineEmits<{ apply: [TrainForm]; close: [] }>()
const key = accountKey('bqtrain.training.presets.1')
interface Preset {
  name: string
  data: Json
}
function list(): Preset[] {
  try {
    const payload = JSON.parse(localStorage.getItem(key) || '[]')
    return Array.isArray(payload)
      ? payload.filter((p) => p && typeof p.name === 'string' && p.data && typeof p.data === 'object')
      : []
  } catch {
    return []
  }
}
const presets = ref(list())
const title = ref(props.form.mode === 'diffusion' ? props.form.media.output_dir : props.form.p.project_name)
const file = ref<HTMLInputElement>()
const error = ref('')
const serialized = computed(() => {
  try {
    return JSON.stringify(trainPayload(props.form), null, 2)
  } catch {
    return ''
  }
})
const json = ref(serialized.value)
async function remember() {
  const name = title.value.trim()
  if (!name) return
  if (presets.value.some((p) => p.name === name) && !(await confirmAction('将替换当前同名预设。', '覆盖预设？')))
    return
  try {
    const next = [{ name, data: parseObject(json.value) }, ...presets.value.filter((p) => p.name !== name)]
    // Normalize instead of writing user-edited credentials or unsupported fields into storage.
    next[0].data = trainPayload(hydrate(next[0].data))
    localStorage.setItem(key, JSON.stringify(next))
    presets.value = next
    notify('预设已保存在本机')
  } catch (e) {
    alertError(e)
  }
}
async function remove(name: string) {
  if (!(await confirmAction('从此设备删除「' + name + '」预设，已创建的训练记录不受影响。', '删除训练预设？')))
    return
  try {
    const next = presets.value.filter((p) => p.name !== name)
    localStorage.setItem(key, JSON.stringify(next))
    presets.value = next
  } catch (e) {
    alertError(e)
  }
}
async function load() {
  const selected = file.value?.files?.[0]
  if (!selected) return
  try {
    if (selected.size > 1024 * 1024) throw new Error('预设文件不能超过 1 MiB。')
    const text = await selected.text()
    const raw: Json = /\.ya?ml$/i.test(selected.name)
      ? (await api('/api/train/config/convert', { yaml: text })).config
      : parseObject(text)
    if (
      !Object.keys(raw).some((k) =>
        ['base_model', 'model_name', 'training_type', 'train_steps', 'max_seq_length'].includes(k)
      )
    )
      throw new Error('无法识别此训练配置。')
    json.value = JSON.stringify(trainPayload(hydrate(raw)), null, 2)
    title.value = selected.name.replace(/\.(json|ya?ml)$/i, '')
    error.value = ''
  } catch (e) {
    alertError(e)
  } finally {
    if (file.value) file.value.value = ''
  }
}
async function apply() {
  try {
    const next = hydrate(parseObject(json.value))
    if (!(await confirmAction('应用后将替换当前表单并清空临时令牌。不会自动启动训练。', '应用当前预设？'))) return
    emit('apply', next)
  } catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
}
async function save(yaml = false) {
  try {
    const data = JSON.stringify(trainPayload(hydrate(parseObject(json.value))), null, 2)
    if (yaml) {
      const preset = await api('/api/train/config/convert', { config: JSON.parse(data) })
      await saveText('training-config.yaml', preset.yaml)
    } else await saveText('training-config.json', data)
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="panel ft-main presets">
    <div class="ft-split">
      <h2 class="ft-caption">
        <FileJson :size="18" />
        训练预设
      </h2>
      <button class="icon" title="关闭" @click="emit('close')"><X :size="16" /></button>
    </div>
    <p class="ft-note">
      使用 BQTrain
      训练请求格式。导出和保存会清除密钥、自定义代码授权和恢复标识，保留数据路径。导入时仅采纳已知参数。
    </p>
    <div v-if="presets.length" class="ft-pills">
      <div v-for="item in presets" :key="item.name" class="ft-row">
        <button
          class="truncate"
          :class="{ active: item.name === title }"
          @click="
            () => {
              title = item.name
              json = JSON.stringify(item.data, null, 2)
              error = ''
            }
          "
        >
          {{ item.name }}
        </button>
        <button class="icon danger" title="删除预设" @click="remove(item.name)"><Trash2 :size="13" /></button>
      </div>
    </div>
    <div class="ft-row">
      <input v-model="title" type="text" maxlength="80" placeholder="预设名称" aria-label="训练预设名称" />
      <button class="secondary" :disabled="!title.trim() || !json" @click="remember">
        <Save :size="15" />
        保存预设
      </button>
    </div>
    <textarea v-model="json" class="ft-code" spellcheck="false" rows="12" aria-label="训练配置 JSON" />
    <p v-if="error" class="ft-error">{{ error }}</p>
    <div class="ft-split">
      <div class="ft-wrap">
        <button class="secondary" @click="file?.click()">
          <Upload :size="14" />
          导入 JSON 或 YAML
        </button>
        <input
          ref="file"
          type="file"
          accept=".json,.yml,.yaml,application/json,application/yaml"
          hidden
          @change="load"
        />
        <button class="secondary" :disabled="!json" @click="save()">
          <Download :size="14" />
          导出 JSON
        </button>
        <button class="secondary" :disabled="!json" @click="save(true)">
          <Download :size="14" />
          导出 YAML
        </button>
        <button class="icon" title="复制当前 JSON" @click="copy(json)"><Copy :size="15" /></button>
      </div>
      <button class="primary" :disabled="!json" @click="apply">
        <Plus :size="15" />
        应用配置
      </button>
    </div>
  </div>
</template>
<style scoped>
.presets {
  margin-bottom: 18px;
}
.ft-pills .ft-row {
  gap: 4px;
  max-width: 260px;
}
</style>
