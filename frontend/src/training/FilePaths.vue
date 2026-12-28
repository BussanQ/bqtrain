<script setup lang="ts">
import { ref, onBeforeUnmount, onDeactivated, watch } from 'vue'
import { FolderOpen, LoaderCircle, Plus, Upload, X } from 'lucide-vue-next'
import { alertError, api, engine, notify, pick } from '../api'
import { browserMode, user } from '../web'
import { datasetExtensions } from '../models/catalog'
import { datasetBody } from '../models/datasetUpload'
import { unique } from './config'

const emit = defineEmits<{
  uploaded: [file: { path: string; label: string; rows?: number }]
  busy: [active: boolean]
}>()
const paths = defineModel<string[]>({ required: true })
defineProps<{ title: string; options: { label: string; path: string }[] }>()
const input = ref('')
const files = ref<HTMLInputElement>()
const sending = ref(false)
const delimiter = ref(','),
  columns = ref(false),
  hovering = ref(false),
  position = ref(0),
  total = ref(0),
  filename = ref('')
const failures = ref<{ name: string; reason: string }[]>([])
const extensions = datasetExtensions(true)
let request: AbortController | undefined
function cancel() {
  request?.abort()
  request = undefined
  if (sending.value) emit('busy', false)
  sending.value = false
  hovering.value = false
}
onBeforeUnmount(cancel)
onDeactivated(cancel)
watch(() => engine.value?.base, cancel)
function add(value: string) {
  if (value.trim()) paths.value = unique([...paths.value, value])
  input.value = ''
}
async function choose() {
  try {
    const path = await pick('dataset')
    if (path) add(path)
  } catch (e) {
    alertError(e)
  }
}
async function send(selection: FileList | null | undefined) {
  hovering.value = false
  if (!selection?.length || sending.value) return
  const chosen = Array.from(selection)
  if (files.value) files.value.value = ''
  const controller = new AbortController()
  request = controller
  emit('busy', true)
  sending.value = true
  failures.value = []
  total.value = chosen.length
  let count = 0
  try {
    for (const [i, file] of chosen.entries()) {
      if (controller.signal.aborted) return
      position.value = i + 1
      filename.value = file.name
      try {
        if (!file.size || !extensions.some((ext) => file.name.toLowerCase().endsWith(ext))) {
          if (/\.(?:docx?|pdf|odt|html?|pptx?|md)$/i.test(file.name))
            throw new Error('请先在数据配方中将文档转换为训练样本。')
          throw new Error('文件为空或不支持此格式。')
        }
        const data = datasetBody(file, delimiter.value, columns.value)
        const r = await api<{ stored_path: string; rows?: number }>(
          '/api/hub/datasets/upload',
          data,
          'POST',
          {},
          controller.signal
        )
        if (controller.signal.aborted) return
        if (!r.stored_path) throw new Error('未收到上传文件路径，请检查数据集列表。')
        const label =
          r.stored_path
            .split(/[\\/]/)
            .at(-1)
            ?.replace(/^[0-9a-f]{32}_/i, '') || file.name
        emit('uploaded', { path: r.stored_path, label, rows: r.rows })
        add(r.stored_path)
        count++
      } catch (e) {
        if (controller.signal.aborted) return
        failures.value.push({ name: file.name, reason: e instanceof Error ? e.message : String(e) })
      }
    }
  } finally {
    if (request === controller) {
      cancel()
      if (count) notify('已添加 ' + count + ' 个数据文件')
    }
  }
}
</script>
<template>
  <div
    class="paths"
    :class="{ hovering }"
    :aria-busy="sending"
    @dragover.prevent.stop="hovering = !sending"
    @dragleave.self="hovering = false"
    @drop.prevent.stop="send($event.dataTransfer?.files)"
  >
    <div class="ft-split">
      <span class="ft-label">{{ title }}</span>
      <div class="ft-row">
        <button v-if="!browserMode" class="ft-link" :disabled="sending" @click="choose">
          <FolderOpen :size="15" />
          选择路径
        </button>
        <button class="ft-link" :disabled="sending" title="复制到后端数据集目录" @click="files?.click()">
          <component :is="sending ? LoaderCircle : Upload" :class="{ 'ft-spin': sending }" :size="15" />
          上传副本
        </button>
        <input
          ref="files"
          hidden
          multiple
          type="file"
          :accept="extensions.join(',')"
          @change="send(files?.files)"
        />
      </div>
    </div>
    <details class="ft-detail">
      <summary>拖放文件或设置导入格式</summary>
      <p class="ft-note">拖放或上传副本时生效。已有文件和本机原件不会被修改。</p>
      <div class="ft-wrap">
        <label class="ft-row">
          CSV 分隔符
          <select v-model="delimiter" :disabled="sending">
            <option value=",">逗号</option>
            <option value=";">分号</option>
          </select>
        </label>
        <label class="ft-check">
          <input type="checkbox" v-model="columns" :disabled="sending" />
          按 Pandas 列式 JSON 读取
        </label>
      </div>
      <p class="ft-note">支持 JSON、JSONL、CSV、TSV、Parquet、Arrow 和 TXT。列式 JSON 上限为 8 MiB。</p>
    </details>
    <div v-if="sending" class="ft-row" role="status">
      <span class="truncate ft-rest">{{ position }} / {{ total }} · {{ filename }}</span>
      <button class="ft-link" @click="cancel">取消剩余上传</button>
    </div>
    <div class="ft-warn" v-if="failures.length" role="alert">
      <p v-for="(v, i) in failures" :key="i">{{ v.name }} · {{ v.reason }}</p>
    </div>
    <select
      v-if="options.length"
      aria-label="选择已有数据集"
      value=""
      @change="
        add(($event.target as HTMLSelectElement).value)
        ;($event.target as HTMLSelectElement).value = ''
      "
    >
      <option value="">从已上传或生成的数据中选择…</option>
      <option v-for="item in options" :key="item.path" :value="item.path">{{ item.label }}</option>
    </select>
    <div class="ft-row" v-if="!user || user.owner">
      <input
        v-model.trim="input"
        :aria-label="title + '文件路径'"
        spellcheck="false"
        placeholder="输入后端文件路径，按回车添加"
        @keydown.enter.prevent="add(input)"
      />
      <button class="secondary" :disabled="!input" @click="add(input)">
        <Plus :size="15" />
        添加
      </button>
    </div>
    <div v-for="(path, index) in paths" :key="path" class="ft-row file">
      <span class="ft-rest truncate" :title="path">{{ path }}</span>
      <button class="icon" title="从本次训练移除" @click="paths = paths.filter((_, i) => i !== index)">
        <X :size="14" />
      </button>
    </div>
  </div>
</template>
<style scoped>
.paths.hovering {
  outline: 2px dashed var(--accent);
  outline-offset: 4px;
  background: var(--tint);
}
.paths .ft-warn {
  overflow-wrap: anywhere;
}
.paths .ft-row select {
  width: auto;
}
.paths {
  display: grid;
  gap: 9px;
  min-width: 0;
}
.file {
  background: var(--soft);
  border-radius: 8px;
  padding: 3px 5px 3px 12px;
  font-size: 12px;
}
.file span {
  direction: rtl;
  text-align: left;
}
</style>
