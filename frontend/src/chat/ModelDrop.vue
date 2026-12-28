<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, shallowRef, watch } from 'vue'
import { Box, LoaderCircle, X } from 'lucide-vue-next'
import { api, canManageHost, notify, pick, route } from '../api'
import { browserMode, remote } from '../web'
import { resourceScope } from './resourceMenu'
import { bytes, type Model } from './protocol'
import type { Chat } from './useChat'

type Candidate = {
  path: string
  name: string
  quant: string
  size: number
  parts: number
  stamp: string
  uploaded: boolean
}
const { chat } = defineProps<{ chat: Chat }>()
const emit = defineEmits<{ drop: [] }>()
const model = shallowRef<Candidate>()
const upload = shallowRef<File[]>([])
const limit = ref(0),
  lane = ref(0),
  busy = ref(false),
  loading = ref(false)
const isModel = (name: string) => /\.gguf$/i.test(name)
const size = computed(() => upload.value.reduce((acc, f) => acc + f.size, 0))
const available = computed(() => route.page === 'chat' && !remote.value && canManageHost())
const replacing = computed(
  () => !chat.compare && chat.models.local.some((m) => m.loaded && m.id !== model.value?.path)
)
let controller: AbortController | undefined
let delayed: ReturnType<typeof setTimeout> | undefined
let droppedAt = -Infinity
function clear() {
  clearTimeout(delayed)
  controller?.abort()
  controller = undefined
  upload.value = []
  model.value = undefined
  limit.value = 0
  busy.value = loading.value = false
}
watch(
  [() => route.key, resourceScope, () => chat.primary.thread?.id, () => chat.compare, () => chat.projectId],
  clear
)
function valid(names: string[]) {
  if (!available.value) {
    notify('请在本机管理员工作区中导入模型。', 'info')
    return false
  }
  if (!names.length || names.length > 1024 || !names.every(isModel)) {
    notify('请只拖入一个 GGUF 基础模型或其完整分片', 'error')
    return false
  }
  return true
}
async function inspect(body: FormData | { paths: string[] }) {
  if (busy.value || loading.value || !available.value) return
  const request = (controller = new AbortController())
  lane.value = chat.compare && !chat.lanes[1]?.model ? 1 : 0
  busy.value = true
  try {
    const item = await api<Candidate>(
      '/api/models/gguf-drop' + (body instanceof FormData ? '?upload=confirmed' : ''),
      body,
      'POST',
      undefined,
      request.signal
    )
    if (request.signal.aborted || !available.value) return
    model.value = item
    upload.value = []
    if (item.uploaded) void chat.models.refresh()
  } catch (e) {
    if (!request.signal.aborted) chat.report(e)
  } finally {
    if (controller === request) busy.value = false
  }
}
function nativeDrop(_x: number, _y: number, paths: string[]) {
  if (route.page !== 'chat' || !paths.some(isModel)) return
  emit('drop')
  droppedAt = performance.now()
  if (busy.value || loading.value) return
  clear()
  if (valid(paths)) void inspect({ paths })
}
function files(items: File[]) {
  if (!items.some((f) => isModel(f.name))) return false
  if (!browserMode) {
    // WebKit can emit both native paths and HTML File objects in either order.
    // The HTML event never reads a GGUF into a chat or uploads it implicitly.
    if (!busy.value && !loading.value && performance.now() - droppedAt > 1200) {
      clearTimeout(delayed)
      delayed = setTimeout(() => {
        if (available.value && !busy.value && !loading.value) void browse()
      }, 1200)
    }
    return true
  }
  if (busy.value || loading.value || !valid(items.map((f) => f.name))) return true
  clear()
  upload.value = items
  const request = (controller = new AbortController())
  void api<{ max_upload_size_mb: number }>(
    '/api/settings/upload-limit',
    undefined,
    'GET',
    undefined,
    request.signal
  )
    .then((v) => {
      if (!request.signal.aborted) limit.value = v.max_upload_size_mb * 1024 ** 2
    })
    .catch((e) => {
      if (!request.signal.aborted) {
        clear()
        chat.report(e)
      }
    })
  return true
}
async function browse() {
  try {
    const at = route.key,
      scope = resourceScope()
    const path = await pick('file', '选择 GGUF 模型')
    if (path && at === route.key && scope === resourceScope() && valid([path])) void inspect({ paths: [path] })
  } catch (e) {
    chat.report(e)
  }
}
function save() {
  if (!upload.value.length || !limit.value || size.value > limit.value) return
  const form = new FormData()
  for (const f of upload.value) form.append('files', f)
  void inspect(form)
}
async function apply(load: boolean) {
  const chosen = model.value
  if (!chosen || !chat.idle || loading.value || !available.value) return
  const target: Model = {
    id: chosen.path,
    name: chosen.name,
    quant: chosen.quant,
    isGGUF: true,
    format: 'gguf',
    dropStamp: chosen.stamp,
  }
  if (load) {
    loading.value = true
    try {
      if (!(await chat.models.load(target, chat.compare))) return
    } finally {
      if (model.value === chosen) loading.value = false
    }
  }
  if (model.value !== chosen || !chat.idle || !available.value) return
  chat.chooser = chat.compare ? lane.value : 0
  chat.select(chat.models.loaded(target) ? chat.models.find(chosen.path, chosen.quant) || target : target)
  clear()
}
onMounted(() => {
  if (!browserMode) window.runtime?.OnFileDrop?.(nativeDrop, true)
})
onBeforeUnmount(() => {
  if (!browserMode) window.runtime?.OnFileDropOff?.()
  clear()
})
defineExpose({ files })
</script>
<template>
  <section v-if="model || upload.length || busy" class="model-drop" aria-label="拖入的模型">
    <LoaderCircle v-if="busy" class="spin" :size="18" />
    <Box v-else :size="18" />
    <template v-if="model">
      <div class="description">
        <b class="truncate" :title="model.path">{{ model.name }}</b>
        <small>
          {{ bytes(model.size) }} · {{ model.parts }} 个文件 ·
          {{ model.uploaded ? '已复制到模型库' : '使用原文件' }}
        </small>
        <small v-if="replacing">加载会替换当前运行的模型。</small>
      </div>
      <select v-if="chat.compare" v-model="lane" aria-label="对比位置" :disabled="loading">
        <option :value="0">A</option>
        <option :value="1">B</option>
      </select>
      <button class="secondary" :disabled="!chat.idle || loading" @click="apply(false)">仅选择</button>
      <button class="primary" :disabled="!chat.idle || loading" @click="apply(true)">
        {{ replacing ? '替换并加载' : '确认加载' }}
      </button>
    </template>
    <div v-else-if="upload.length" class="description">
      <b class="truncate">{{ upload[0].name }}</b>
      <small>
        {{ bytes(size) }} · {{ upload.length }} 个文件 ·
        {{ busy ? '正在复制到模型库…' : '确认后复制到 Go 服务所在的电脑' }}
      </small>
      <small v-if="limit && size > limit" class="warning">
        超过当前上传上限 {{ bytes(limit) }}，可选择服务端已有的模型。
      </small>
    </div>
    <span class="description" v-else>正在检查 GGUF 文件…</span>
    <button v-if="upload.length && !busy" class="primary" :disabled="!limit || size > limit" @click="save">
      确认复制
    </button>
    <button class="icon" :disabled="loading" title="取消选择" @click="clear"><X :size="16" /></button>
  </section>
</template>
<style scoped>
.model-drop {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--border);
  background: var(--surface);
  border-radius: 12px;
  margin: 0 18px 10px;
  font-size: 13px;
  flex: none;
}
.description {
  flex: 1;
  min-width: 0;
}
.description > * {
  display: block;
  line-height: 1.55;
}
small {
  color: var(--muted);
  font-size: 12px;
}
small.warning {
  color: var(--danger);
}
button {
  flex: none;
  font-size: 12px;
}
select {
  width: 64px;
}
</style>
