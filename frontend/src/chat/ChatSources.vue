<script setup lang="ts">
import { label as translateUI } from '../words'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { FilePlus, FileText, RefreshCw, Search, Trash2 } from 'lucide-vue-next'
import { api, confirmAction, notify, upload } from '../api'
import type { ChatSettings } from './protocol'
import type { Chat } from './useChat'
import { searchBody, type DocumentInfo, type Reference } from './retrieval'
import SourceCitations from './SourceCitations.vue'

const props = defineProps<{ chat: Chat; settings: ChatSettings }>()
const emit = defineEmits<{ busy: [value: boolean] }>()
const file = ref<HTMLInputElement>()
const query = ref(props.chat.draft)
const documents = ref<DocumentInfo[]>([])
const results = ref<Reference[]>()
const busy = ref(false)
const uploading = ref(false)
const error = ref('')
const threadId = computed(() => props.chat.primary.thread?.id)
const kb = computed(() => (props.settings.ragSource.type === 'kb' ? props.settings.ragSource.kbId : ''))
const scope = computed(() => {
  if (kb.value) return ['/api/rag/knowledge-bases/' + encodeURIComponent(kb.value) + '/documents']
  return [
    ...(threadId.value ? ['/api/rag/threads/' + encodeURIComponent(threadId.value) + '/documents'] : []),
    ...(props.chat.projectId
      ? ['/api/rag/projects/' + encodeURIComponent(props.chat.projectId) + '/documents']
      : []),
  ]
})
const labels: Record<string, string> = {
  pending: '等待索引',
  running: '正在索引',
  completed: '已索引',
  failed: '索引失败',
  error: '索引失败',
}
let disposed = false
let seq = 0
let timer: ReturnType<typeof setTimeout> | undefined
async function refresh() {
  const ticket = ++seq
  clearTimeout(timer)
  error.value = ''
  try {
    const groups = await Promise.all(scope.value.map((url) => api<{ documents: DocumentInfo[] }>(url)))
    if (ticket !== seq || disposed) return
    documents.value = groups.flatMap((g) => g.documents)
    if (documents.value.some((d) => ['running', 'pending'].includes(d.status))) timer = setTimeout(refresh, 1350)
  } catch (e) {
    if (ticket === seq) error.value = e instanceof Error ? e.message : String(e)
  }
}
watch(
  scope,
  () => {
    documents.value = []
    results.value = undefined
    void refresh()
  },
  { immediate: true }
)
watch(
  () => [query.value, props.settings.ragMode, props.settings.ragTopK, props.settings.ragAutoInjectMinScore],
  () => {
    results.value = undefined
  }
)
onBeforeUnmount(() => {
  disposed = true
  seq++
  clearTimeout(timer)
})
async function uploadFiles(event: Event) {
  const el = event.target as HTMLInputElement
  const files = Array.from(el.files || [])
  el.value = ''
  if (!files.length || uploading.value) return
  uploading.value = true
  emit('busy', true)
  try {
    const thread = await props.chat.documentThread()
    if (!thread) return
    for (const input of files) {
      const data = new FormData()
      data.set('file', input)
      await upload('/api/rag/threads/' + encodeURIComponent(thread.id) + '/documents', data)
    }
    notify('文档已提交索引。')
  } catch (e) {
    props.chat.report(e)
  } finally {
    uploading.value = false
    emit('busy', false)
    if (!disposed) void refresh()
  }
}
async function remove(document: DocumentInfo) {
  if (!(await confirmAction('从本对话移除「' + document.filename + '」及其检索索引？'))) return
  try {
    await api('/api/rag/documents/' + encodeURIComponent(document.id), undefined, 'DELETE')
    results.value = undefined
    await refresh()
  } catch (e) {
    props.chat.report(e)
  }
}
async function search() {
  if (busy.value || !scope.value.length || !query.value.trim()) return
  busy.value = true
  try {
    const response = await api<{ results: Reference[] }>(
      '/api/rag/search',
      searchBody(query.value, props.settings, threadId.value, props.chat.projectId)
    )
    results.value = response.results
  } catch (e) {
    props.chat.report(e)
  } finally {
    busy.value = false
  }
}
</script>
<template>
  <div class="sources">
    <div class="between">
      <span class="muted">{{ documents.length }} 份资料</span>
      <button type="button" class="icon" title="刷新资料" @click="refresh"><RefreshCw :size="14" /></button>
    </div>
    <p v-if="error" role="alert" class="danger">{{ error }}</p>
    <div v-if="documents.length" class="docs">
      <div v-for="d in documents" :key="d.id" class="row">
        <FileText :size="14" />
        <span class="truncate" :title="d.filename">{{ d.filename }}</span>
        <small class="muted" :title="d.error || d.status">
          {{ d.projectId ? '项目 · ' : '' }}{{ translateUI(labels[d.status] || d.status)
          }}{{ d.numChunks ? ' · ' + d.numChunks + ' 段' : '' }}
        </small>
        <button
          v-if="d.threadId === threadId && !d.managed && !kb && threadId"
          type="button"
          class="icon danger"
          title="移除资料"
          @click="remove(d)"
        >
          <Trash2 :size="13" />
        </button>
      </div>
    </div>
    <template v-if="!kb && !chat.compare">
      <input ref="file" hidden type="file" multiple @change="uploadFiles" />
      <button type="button" class="secondary" :disabled="uploading || !chat.idle" @click="file?.click()">
        <FilePlus :size="15" />
        {{ uploading ? '正在添加…' : threadId ? '为本对话添加文档' : '创建对话并添加文档' }}
      </button>
    </template>
    <div v-if="scope.length" class="row">
      <input
        v-model="query"
        type="search"
        aria-label="检索测试"
        placeholder="输入问题，预览匹配片段"
        @keydown.enter.prevent="search"
      />
      <button type="button" class="secondary" :disabled="busy || !query.trim()" @click="search">
        <Search :size="14" />
        检索
      </button>
    </div>
    <SourceCitations v-if="results?.length" :references="results" />
    <p class="muted" v-else-if="results">未找到匹配片段，请更改问题或降低相关度阈值。</p>
  </div>
</template>
<style scoped>
.sources {
  display: grid;
  gap: 9px;
  min-width: 0;
  font-size: 12px;
}
.sources .between {
  height: 24px;
}
.docs {
  max-height: 188px;
  overflow: auto;
  display: grid;
  gap: 5px;
  min-width: 0;
}
.docs .row {
  min-height: 30px;
  gap: 5px;
}
.docs span {
  margin-right: auto;
}
.docs small {
  white-space: nowrap;
}
.docs .icon {
  width: 24px;
  height: 24px;
}
.sources p {
  white-space: pre-wrap;
  line-height: 1.6;
  overflow-wrap: anywhere;
}
.sources button {
  font-size: 12px;
}
</style>
