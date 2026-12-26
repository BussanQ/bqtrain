<script setup lang="ts">
import { ref, computed } from 'vue'
import { Check, CircleAlert, FileText, LoaderCircle, UploadCloud, X } from 'lucide-vue-next'
import { nativeOwner, upload } from '../api'
import { datasetExtensions, datasetTypeLabel, errorText, size } from './catalog'
import CatalogDialog from './CatalogDialog.vue'

type Entry = { file: File; status: 'ready' | 'sending' | 'done' | 'failed'; reason?: string; path?: string }
const props = defineProps<{ initial?: File[] }>()
const emit = defineEmits<{ close: []; done: [path?: string] }>()
const input = ref<HTMLInputElement>()
const extensions = computed(() => datasetExtensions(nativeOwner()))
const files = ref<Entry[]>([])
const invalid = ref<string[]>([])
const hovering = ref(false)
const busy = ref(false)
const delimiter = ref(',')
const columnJSON = ref(false)
const success = computed(() => files.value.filter((item) => item.status === 'done'))
const queued = computed(() => files.value.filter((item) => item.status === 'ready' || item.status === 'failed'))
const hasCSV = computed(() => files.value.some((item) => /\.csv$/i.test(item.file.name)))
const hasJSON = computed(() => files.value.some((item) => /\.json$/i.test(item.file.name)))
const label = { ready: '待上传', sending: '正在上传', done: '已完成', failed: '上传失败' }
function add(values: FileList | File[] | null) {
  hovering.value = false
  if (!values || busy.value) return
  invalid.value = []
  for (const file of values) {
    if (!extensions.value.some((ext) => file.name.toLowerCase().endsWith(ext)) || !file.size) {
      invalid.value.push(file.name)
      continue
    }
    if (
      !files.value.some(
        (item) =>
          item.file.name === file.name &&
          item.file.size === file.size &&
          item.file.lastModified === file.lastModified
      )
    )
      files.value.push({ file, status: 'ready' })
  }
  if (input.value) input.value.value = ''
}
function close() {
  if (success.value.length) emit('done')
  else emit('close')
}
async function submit() {
  if (busy.value) return
  busy.value = true
  try {
    for (const entry of queued.value) {
      entry.status = 'sending'
      entry.reason = undefined
      const data = new FormData()
      data.set('file', entry.file)
      if (columnJSON.value && /\.json$/i.test(entry.file.name)) data.set('json_columns', 'true')
      if (/\.csv$/i.test(entry.file.name)) data.set('csv_delimiter', delimiter.value)
      try {
        entry.path = (await upload<{ stored_path: string }>('/api/hub/datasets/upload', data)).stored_path
        entry.status = 'done'
      } catch (e) {
        entry.status = 'failed'
        entry.reason = errorText(e)
      }
    }
    if (!queued.value.length && success.value.length)
      emit('done', success.value.length === 1 ? success.value[0].path : undefined)
  } finally {
    busy.value = false
  }
}
add(props.initial || [])
</script>
<template>
  <CatalogDialog title="上传数据集" :width="615" :locked="busy" @close="close">
    <div class="stack">
      <input
        hidden
        ref="input"
        type="file"
        multiple
        :accept="extensions.join(',')"
        @change="add(input?.files || null)"
      />
      <button
        class="drop"
        :class="{ over: hovering }"
        :disabled="busy"
        @click="input?.click()"
        @dragover.prevent="hovering = true"
        @dragleave="hovering = false"
        @drop.prevent.stop="add($event.dataTransfer?.files || null)"
      >
        <UploadCloud :size="25" class="ok" />
        <b>选择文件或拖放到这里</b>
        <span class="hint">支持 {{ datasetTypeLabel(nativeOwner()) }}，可多选</span>
      </button>
      <div v-if="invalid.length" class="error-box">跳过空文件或不支持的格式。{{ invalid.join('、') }}</div>
      <div v-if="hasJSON || hasCSV" class="wrap-row">
        <label v-if="hasCSV" class="row">
          CSV 分隔符
          <select v-model="delimiter" :disabled="busy">
            <option value=",">逗号</option>
            <option value=";">分号</option>
          </select>
        </label>
        <label v-if="hasJSON" class="check">
          <input type="checkbox" v-model="columnJSON" :disabled="busy" />
          按 Pandas 列式 JSON 读取
        </label>
      </div>
      <div v-if="files.length" class="cat-table">
        <div v-for="(entry, i) in files" :key="i" class="entry">
          <component
            :is="
              entry.status === 'done'
                ? Check
                : entry.status === 'failed'
                  ? CircleAlert
                  : entry.status === 'sending'
                    ? LoaderCircle
                    : FileText
            "
            :class="{
              spin: entry.status === 'sending',
              bad: entry.status === 'failed',
              ok: entry.status === 'done',
            }"
            :size="17"
          />
          <div class="push">
            <strong class="truncate">{{ entry.file.name }}</strong>
            <p class="hint">{{ size(entry.file.size) }} · {{ label[entry.status] }}</p>
            <p class="bad" v-if="entry.reason">{{ entry.reason }}</p>
          </div>
          <button
            class="icon"
            v-if="entry.status !== 'done'"
            :disabled="busy"
            aria-label="移除文件"
            @click="files.splice(i, 1)"
          >
            <X :size="15" />
          </button>
        </div>
      </div>
      <p class="hint">文件将复制到当前工作区，源文件不会被修改。</p>
    </div>
    <template #footer>
      <span v-if="files.length" class="hint push">{{ success.length }} / {{ files.length }} 个文件已上传</span>
      <button :disabled="busy" @click="close">{{ success.length ? '完成' : '取消' }}</button>
      <button class="primary" :disabled="busy || !queued.length" @click="submit">
        <LoaderCircle v-if="busy" class="spin" :size="15" />
        {{ busy ? '上传中' : queued.some((item) => item.status === 'failed') ? '重试未完成文件' : '开始上传' }}
      </button>
    </template>
  </CatalogDialog>
</template>
<style scoped>
.drop {
  display: flex;
  flex-direction: column;
  gap: 9px;
  border: 1px dashed var(--border);
  border-radius: 13px;
  padding: 28px;
}
.drop:hover,
.drop.over {
  background: var(--tint);
  border-color: var(--accent);
}
strong {
  display: block;
  font-size: 13px;
}
.bad {
  overflow-wrap: anywhere;
  font-size: 12px;
}
.row select {
  width: auto;
}
</style>
