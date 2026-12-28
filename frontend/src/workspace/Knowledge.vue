<script setup lang="ts">
import { ref, computed, watch } from 'vue'
import {
  Plus,
  BookOpenText,
  Pencil,
  Trash2,
  MessageSquare,
  UploadCloud,
  RefreshCw,
  Download,
  Search,
  Link2,
  FolderSync,
  Settings2,
  Loader2,
  Link2Off,
} from 'lucide-vue-next'
import { browserMode, user } from '../web'
import DocumentOptions from './DocumentOptions.vue'
import { nativeOwner, api, confirmAction, desktop, navigate, upload, download, notify, route } from '../api'
import { esc, date, useLoad, useAction, errorText } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'
const props = defineProps<{ project?: string }>()
const bases = ref<any[]>([]),
  docs = ref<any[]>([]),
  links = ref<any[]>([]),
  sources = ref<any[]>([])
const selected = ref(route.params.kb || ''),
  unavailable = ref(''),
  mode = ref('docs')
const editing = ref(''),
  name = ref(''),
  description = ref(''),
  popup = ref(''),
  source = ref(''),
  sync = ref(true)
const query = ref(''),
  searchMode = ref('hybrid'),
  count = ref(8),
  minimum = ref(0),
  results = ref<any[]>(),
  queryError = ref('')
const files = ref<HTMLInputElement>(),
  ocr = ref(false),
  language = ref(''),
  vision = ref(''),
  linkOcr = ref(false),
  linkLanguage = ref(''),
  embedding = ref<any>(),
  uploadProgress = ref('')
const active = computed(() => bases.value.find((k) => k.id === selected.value))
const owner = computed(() => props.project || selected.value)
const projectNative = computed(() => !!props.project && nativeOwner())
const nativeIndex = computed(() => nativeOwner())
const root = '/api/rag/'
const base = computed(() => root + (props.project ? 'projects/' : 'knowledge-bases/') + esc(owner.value))
const local = computed(() => user.value?.owner !== false)
const stateNames: Record<string, string> = {
  completed: '已索引',
  failed: '失败',
  INDEXED: '已索引',
  pending: '等待中',
  running: '处理中',
  cancelled: '已取消',
  queued: '队列中',
  error: '失败',
  idle: '空闲',
}
const { busy, perform } = useAction()
async function load() {
  if (!props.project) {
    const response = await api(root + 'knowledge-bases')
    bases.value = response.knowledgeBases
    unavailable.value = response.ragAvailable ? '' : response.ragUnavailableReason || '当前运行时不支持检索'
    if (!active.value) selected.value = bases.value[0]?.id || ''
    if (unavailable.value) return
    embedding.value = await api(root + 'reembed').catch(() => null)
  }
  if (!owner.value) {
    docs.value = []
    links.value = []
    return
  }
  const id = owner.value
  const documents = base.value + '/documents'
  const folders = api(
    root + 'linked-folders?scope_type=' + (props.project ? 'project' : 'knowledge_base') + '&scope_id=' + esc(id)
  )
  // Opening a project can synchronize linked sources. Read the document
  // list after that transaction so additions and removals appear together.
  const [d, f] = await Promise.all([
    projectNative.value ? folders.then(() => api(documents)) : api(documents),
    folders,
  ])
  if (id !== owner.value) return
  docs.value = d.documents
  links.value = f.linkedFolders
}
const { reload, error, loading } = useLoad(load, 6500)
function select(id: string) {
  selected.value = id
  mode.value = 'docs'
  docs.value = []
  links.value = []
  results.value = undefined
  query.value = ''
  load()
}
watch(
  () => route.key,
  () => {
    if (!props.project && route.page === 'knowledge' && route.params.kb) select(route.params.kb)
  }
)
function edit(k?: any) {
  editing.value = k?.id || ''
  name.value = k?.name || ''
  description.value = k?.description || ''
  popup.value = 'edit'
}
function submit() {
  if (!name.value.trim()) return
  perform(async () => {
    const data = await api(
      root + 'knowledge-bases' + (editing.value ? '/' + esc(editing.value) : ''),
      { name: name.value.trim(), description: description.value },
      editing.value ? 'PATCH' : 'POST'
    )
    selected.value = editing.value || data.id
    popup.value = ''
    results.value = undefined
    mode.value = 'docs'
    await load()
  })
}
async function removeBase() {
  if (
    !(await confirmAction(
      '将永久删除「' + active.value?.name + '」和其中的文档索引。原始关联目录不受影响。',
      '删除知识库？'
    ))
  )
    return
  await api(base.value, undefined, 'DELETE')
  selected.value = ''
  results.value = undefined
  await load()
}
function add() {
  const selectedFiles = Array.from(files.value?.files || [])
  if (!selectedFiles.length) return
  const path = base.value + '/documents'
  perform(async () => {
    try {
      for (const [i, f] of selectedFiles.entries()) {
        uploadProgress.value = i + 1 + ' / ' + selectedFiles.length
        const data = new FormData()
        data.append('file', f)
        if (ocr.value) data.append('ocr', 'true')
        data.append('ocr_language', language.value)
        if (vision.value) {
          data.append('caption', 'true')
          data.append('vision_model', vision.value)
        }
        await upload(path, data)
      }
      notify(
        nativeIndex.value ? '文档已在本机完成索引。' : '已提交索引任务。首次使用可能需要下载嵌入模型。',
        'info'
      )
    } finally {
      uploadProgress.value = ''
      await load()
    }
  })
  if (files.value) files.value.value = ''
}
async function removeDoc(d: any) {
  if (!(await confirmAction('移除「' + d.filename + '」及其在此处的索引？'))) return
  await api(root + 'documents/' + esc(d.id), undefined, 'DELETE')
  await load()
}
async function saveDoc(d: any) {
  const signed = await api(root + 'documents/' + esc(d.id) + '/file-url')
  if (
    projectNative.value &&
    signed.url !== base.value.replace('/api/rag/', '/api/chat/') + '/documents/' + esc(d.id)
  )
    throw new Error('项目文档地址已失效，请刷新后再试。')
  await download(signed.url, d.filename.replace(/[\\/:*?"<>|]/g, '-'))
}
function linkPicker() {
  perform(async () => {
    sources.value = await api(root + 'server-source-folders')
      .then((d) => d.folders)
      .catch(() => [])
    source.value = sources.value[0]?.id || ''
    name.value = ''
    sync.value = true
    popup.value = 'link'
  })
}
function submitLink(native = false) {
  perform(async () => {
    const path = base.value
    const lease = native ? await desktop().PickWorkspaceFolder() : ''
    if (native && !lease) return
    const result = await api(path + (native ? '/linked-folders' : '/server-linked-folders'), {
      autoSync: sync.value,
      background: true,
      ocr: linkOcr.value,
      language: linkLanguage.value,
      displayName: name.value || undefined,
      ...(native ? { nativePathLease: lease } : { serverFolderId: source.value }),
    })
    if (result?.error) notify(result.error, 'error')
    popup.value = ''
    await load()
  })
}
async function linkAction(f: any, op: string) {
  let path = root + 'linked-folders/' + esc(f.id)
  if (op === 'unlink') {
    if (!(await confirmAction('停止同步「' + f.displayName + '」并移除此目录的索引？磁盘文件会保留。'))) return
    await api(path + '?remove_index=true', undefined, 'DELETE')
  } else if (op === 'auto') await api(path, { autoSync: !f.autoSync }, 'PATCH')
  else {
    if (op === 'rebuild' && !(await confirmAction('重新处理此目录的全部文档并生成索引？'))) return
    const result = await api(path + '/' + op, { background: true })
    if (result?.error) notify(result.error, 'error')
  }
  await load()
}
async function reembed() {
  const cancel = embedding.value?.job?.status === 'running'
  if (!cancel && !(await confirmAction('使用当前嵌入模型重新索引旧版文档？'))) return
  await api(root + 'reembed' + (cancel ? '/cancel' : ''), {})
  await load()
}
async function search() {
  const key = base.value
  if (!query.value.trim()) return
  queryError.value = ''
  perform(async () => {
    try {
      const r = await api(root + 'search', {
        query: query.value.trim(),
        mode: searchMode.value,
        top_k: count.value,
        min_score: minimum.value,
        ...(props.project ? { project_id: owner.value } : { kb_id: owner.value }),
      })
      if (key === base.value) results.value = r.results
    } catch (e) {
      queryError.value = errorText(e)
    }
  })
}
</script>
<template>
  <div class="space kb" :class="{ page: !project }">
    <div class="page-head" v-if="!project">
      <div>
        <h1>知识库</h1>
        <p>为对话提供可检索的参考资料</p>
      </div>
      <div class="row">
        <button class="secondary" @click="navigate('settings', { tab: 'embedding' })">
          <Settings2 :size="15" />
          嵌入模型
        </button>
        <button class="primary" @click="edit()" :disabled="!!unavailable">
          <Plus :size="16" />
          新建知识库
        </button>
      </div>
    </div>
    <p class="hint" v-if="nativeIndex">
      支持文本、PDF、图片、Office 文档、HTML 和电子书。上传文件最多 32 MiB，关联文档最多 8 MiB，单份正文最多 1
      MiB。上传时保留原文件，关联资料从选定目录读取。
    </p>
    <div class="failure" v-if="error || unavailable">{{ error || unavailable }}</div>
    <div
      class="between callout"
      v-if="!project && (embedding?.staleDocuments || embedding?.job?.status === 'running')"
    >
      {{ embedding.staleDocuments }} 份文档使用了其他嵌入模型
      <button class="secondary" @click="reembed">
        {{ embedding.job?.status === 'running' ? '取消重新索引' : '重新索引' }}
      </button>
    </div>
    <Blank
      v-if="!owner"
      :loading="loading"
      title="创建第一个知识库"
      info="上传文档后，可以在对话中引用这些资料。"
      :icon="BookOpenText"
    >
      <button v-if="!unavailable" class="secondary" @click="edit()">新建知识库</button>
    </Blank>
    <div class="kb-content" v-else :class="{ inline: !!project }">
      <aside v-if="!project">
        <button v-for="k in bases" :key="k.id" :class="{ selected: k.id === selected }" @click="select(k.id)">
          <BookOpenText :size="16" />
          <span class="truncate">{{ k.name }}</span>
          <small>{{ k.indexedCount }} / {{ k.documentCount }}</small>
        </button>
      </aside>
      <div class="stack">
        <div class="between" v-if="!project">
          <div class="fill">
            <h2 class="break">{{ active?.name }}</h2>
            <p class="hint">{{ active?.description || '已索引 ' + (active?.indexedCount || 0) + ' 份文档' }}</p>
          </div>
          <div class="tools">
            <button class="icon" @click="edit(active)" title="编辑知识库"><Pencil :size="15" /></button>
            <button class="icon danger" @click="removeBase" title="删除知识库"><Trash2 :size="15" /></button>
            <button class="secondary" @click="navigate('chat', { new: '1', kb: selected })">
              <MessageSquare :size="15" />
              开始对话
            </button>
          </div>
        </div>
        <div class="tabs-row">
          <button :class="{ active: mode === 'docs' }" @click="mode = 'docs'">
            文档
            <span class="badge">{{ docs.length }}</span>
          </button>
          <button v-if="local" :class="{ active: mode === 'folders' }" @click="mode = 'folders'">
            关联目录
            <span class="badge">{{ links.length }}</span>
          </button>
          <button :class="{ active: mode === 'search' }" @click="mode = 'search'">检索测试</button>
        </div>
        <template v-if="mode === 'docs'">
          <div class="tools">
            <button class="primary" :disabled="busy" @click="files?.click()">
              <UploadCloud :size="15" />
              {{ uploadProgress || '添加文档' }}
            </button>
            <input ref="files" hidden type="file" multiple @change="add" />
            <DocumentOptions v-model:ocr="ocr" v-model:language="language" v-model:model="vision" />
            <div class="fill" />
            <button class="icon" title="刷新" @click="reload">
              <RefreshCw :size="15" :class="{ spin: loading }" />
            </button>
          </div>
          <div v-if="docs.length" class="panel list">
            <div class="between" v-for="d of docs" :key="d.id">
              <div class="fill">
                <h3 class="break">{{ d.filename }}</h3>
                <p class="hint">{{ date(d.createdAt) }} · {{ d.numChunks }} 个片段</p>
                <p class="danger break" v-if="d.error">{{ d.error }}</p>
              </div>
              <span class="badge" :class="{ tinted: d.status === 'completed' }">
                {{ stateNames[d.status] || d.status }}
              </span>
              <button
                v-if="!nativeIndex || d.downloadable"
                class="icon"
                title="保存文件"
                :disabled="busy"
                @click="perform(() => saveDoc(d))"
              >
                <Download :size="15" />
              </button>
              <button
                class="icon danger"
                :title="d.managed ? '请从关联目录移除原文档后同步' : '移除文档'"
                :disabled="d.managed || busy"
                @click="perform(() => removeDoc(d))"
              >
                <Trash2 :size="15" />
              </button>
            </div>
          </div>
          <Blank
            v-else
            title="还没有文档"
            :info="
              nativeIndex
                ? '可上传文本、PDF 或办公文档，无需下载嵌入模型。'
                : '可上传 PDF、文本或办公文档，首次生成向量时可能需要下载嵌入模型。'
            "
          />
        </template>
        <template v-else-if="mode === 'folders'">
          <p class="hint">
            自动同步约每分钟检查一次，打开资料或检索时也会检查，至少间隔 15 秒。隐藏文件和符号链接会跳过。
          </p>
          <div class="tools">
            <button class="secondary" @click="linkPicker">
              <Link2 :size="15" />
              关联文件夹
            </button>
          </div>
          <div v-for="f in links" :key="f.id" class="panel stack">
            <div class="between">
              <h3 class="break">{{ f.displayName }}</h3>
              <span class="badge">{{ stateNames[f.status] || f.status }}</span>
            </div>
            <div class="hint">
              {{ f.documentCount }} 个文件 · 上次同步 {{ date(f.lastSyncedAt) }} · 失败 {{ f.failureCount }} 个
            </div>
            <p class="danger" v-if="f.error">{{ f.error }}</p>
            <div class="tools">
              <label class="check">
                <input
                  type="checkbox"
                  :checked="f.autoSync"
                  :disabled="busy"
                  @click.prevent="perform(() => linkAction(f, 'auto'))"
                />
                自动同步
              </label>
              <div class="fill" />
              <button
                class="secondary"
                @click="perform(() => linkAction(f, 'sync'))"
                :disabled="busy || !!f.activeJobId"
              >
                <FolderSync :size="15" />
                同步
              </button>
              <button v-if="f.activeJobId" @click="perform(() => linkAction(f, 'cancel'))">取消同步</button>
              <button @click="perform(() => linkAction(f, 'rebuild'))" :disabled="busy || !!f.activeJobId">
                重建
              </button>
              <button
                class="icon danger"
                title="取消关联"
                :disabled="busy"
                @click="perform(() => linkAction(f, 'unlink'))"
              >
                <Link2Off :size="15" />
              </button>
            </div>
          </div>
          <Blank v-if="!links.length" title="没有关联目录" info="选择文档目录后，将为其中支持的文件建立索引。" />
        </template>
        <template v-else>
          <form class="panel stack" @submit.prevent="search">
            <textarea rows="3" v-model="query" placeholder="输入检索问题或关键词" required />
            <div class="grid3">
              <label>
                检索方式
                <select v-model="searchMode">
                  <option value="hybrid">混合</option>
                  <option value="lexical">关键词</option>
                  <option value="dense">向量</option>
                </select>
              </label>
              <label>
                最多返回
                <input type="number" min="1" max="50" v-model.number="count" required />
              </label>
              <label>
                最低得分
                <input type="number" step=".01" min="0" max="1" v-model.number="minimum" required />
              </label>
            </div>
            <button class="primary" :disabled="busy || !query.trim()">
              <Loader2 v-if="busy" :size="16" class="spin" />
              <Search v-else :size="15" />
              检索
            </button>
          </form>
          <div v-if="queryError" class="failure">{{ queryError }}</div>
          <Blank v-else-if="results && !results.length" title="没有匹配内容" />
          <div v-for="hit in results" :key="hit.chunkId" class="panel">
            <div class="between">
              <b>{{ hit.filename }} {{ hit.page ? '· 第 ' + hit.page + ' 页' : '' }}</b>
              <span class="badge tinted">{{ hit.score.toFixed(4) }}</span>
            </div>
            <p class="info">{{ hit.text }}</p>
          </div>
        </template>
      </div>
    </div>
    <Sheet v-if="popup === 'edit'" :title="editing ? '编辑知识库' : '新建知识库'" @close="popup = ''" :busy="busy">
      <form class="stack" @submit.prevent="submit">
        <label>
          名称
          <input v-model="name" required autofocus maxlength="200" placeholder="例如 产品手册" />
        </label>
        <label>
          说明
          <textarea rows="4" v-model="description" placeholder="可选，说明资料范围"></textarea>
        </label>
        <div class="end"><button class="primary" :disabled="busy || !name.trim()">保存</button></div>
      </form>
    </Sheet>
    <Sheet v-if="popup === 'link'" title="关联文件夹" @close="popup = ''" :busy="busy">
      <div class="stack">
        <p class="info">选定目录的内容会被索引。请选择专门存放参考资料的文件夹。</p>
        <label>
          显示名称
          <input v-model="name" placeholder="默认使用文件夹名称" />
        </label>
        <label class="check">
          <input type="checkbox" v-model="sync" />
          自动同步改变的文件
        </label>
        <DocumentOptions folder v-model:ocr="linkOcr" v-model:language="linkLanguage" />
        <label v-if="sources.length">
          服务器目录
          <select v-model="source">
            <option v-for="s in sources" :key="s.id" :value="s.id">{{ s.displayName }}</option>
          </select>
        </label>
        <p v-else-if="!local" class="info">
          服务器未配置来源目录，请在服务器设置 BQTRAIN_RAG_SOURCE_FOLDERS 后重新启动服务。
        </p>
      </div>
      <template #footer>
        <button v-if="source" class="secondary" @click="submitLink(false)" :disabled="busy">关联服务器目录</button>
        <button v-if="local" class="primary" @click="submitLink(true)" :disabled="busy">
          {{ browserMode ? '选择服务端路径' : '选择本机文件夹' }}
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.kb-content {
  display: grid;
  grid-template-columns: minmax(178px, 22%) minmax(0, 1fr);
  gap: 26px;
  align-items: start;
}
.kb-content.inline {
  display: block;
}
.kb-content aside {
  display: grid;
  gap: 4px;
  padding-right: 14px;
  border-right: 1px solid var(--border);
}
aside button {
  justify-content: flex-start;
  gap: 8px;
  padding: 11px 12px;
  min-width: 0;
}
aside button.selected {
  background: var(--tint);
  color: var(--accent);
}
aside small {
  font-size: 11px;
  margin-left: auto;
  color: var(--muted);
}
.tabs-row {
  margin: 0;
}
</style>
