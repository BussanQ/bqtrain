<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { fileActions } from './resourceMenu'
import {
  Ellipsis,
  ChevronUp,
  Folder,
  FileText,
  Download,
  Trash2,
  ExternalLink,
  RefreshCw,
  Upload,
} from 'lucide-vue-next'
import { api, blob, download, confirmAction, notify, upload } from '../api'
import { useAction, bytes, esc } from '../workspace/common'
import DiffViewer from '../workspace/DiffViewer.vue'
import { threadPath } from './generation'
import Dialog from './Dialog.vue'
const { thread, edits, idle, project } = defineProps<{
  thread: string
  edits: boolean
  idle: boolean
  project?: string
}>()
const emit = defineEmits<{ jump: [string] }>()
const base = threadPath(thread)
const files = project ? '/api/chat/projects/' + esc(project) + '/files/' : base + '/workdir/'
const tree = project ? files.slice(0, -1) : files + 'tree'
type Row = {
  kind: string
  name: string
  path: string
  fingerprint: string
  size?: number
  message: string
  interrupted?: boolean
}
type Patch = { diff?: string; truncated?: boolean; binary?: boolean; untracked?: boolean }
const list = ref<Row[]>([]),
  filter = ref(''),
  folder = ref(''),
  scope = ref('latest'),
  showHidden = ref(false),
  partial = ref(false)
const ignore = ref(false),
  changes = ref<Record<string, Patch>>({}),
  opened = ref<string[]>([])
const title = ref(''),
  content = ref(''),
  mode = ref(''),
  editing = ref<Row>(),
  file = ref<HTMLInputElement>()
const { perform, busy } = useAction()
const hidden = ref(true)
const names: Record<string, string> = {
  added: '新增',
  deleted: '已删除',
  modified: '改动',
  unchanged: '无净变化',
  untracked: '未追踪',
}
const visible = computed(() =>
  list.value.filter(
    (row) =>
      (!edits || !hidden.value || row.kind !== 'unchanged') &&
      (row.path || row.name).toLowerCase().includes(filter.value.toLowerCase())
  )
)
const path = (name: string) => (folder.value ? folder.value + '/' + name : name)
const url = (row: Row) => files + 'content?path=' + esc(path(row.name))
let seq = 0
async function reload() {
  const key = ++seq
  opened.value = []
  changes.value = {}
  const out = await api(
    edits
      ? base + '/edits?scope=' + scope.value
      : tree + '?show_hidden=' + showHidden.value + '&path=' + esc(folder.value)
  )
  if (key !== seq) return
  list.value = edits ? out.files : out.entries
  partial.value = out.truncated
}
watch(
  [() => edits, folder, scope, showHidden],
  () => {
    void perform(reload)
  },
  { immediate: true }
)
async function patch(row: Row) {
  if (changes.value[row.path]) return
  const data = await api(
    base +
      '/edits?' +
      new URLSearchParams({ scope: scope.value, path: row.path, ignore_space: String(ignore.value) })
  )
  changes.value[row.path] = data
}
async function toggle(row: Row) {
  if (opened.value.includes(row.path)) {
    opened.value = opened.value.filter((name) => name !== row.path)
    return
  }
  await patch(row)
  opened.value.push(row.path)
}
function all() {
  if (opened.value.length) {
    opened.value = []
    return
  }
  void perform(async () => {
    for (const row of visible.value.slice(0, 50)) await toggle(row)
    if (visible.value.length > 50) notify('已展开前 50 项，可继续单独展开其余文件。', 'info')
  })
}
function whitespace(value: boolean) {
  ignore.value = value
  changes.value = {}
  void perform(async () => {
    for (const row of visible.value.filter((x) => opened.value.includes(x.path))) await patch(row)
  })
}
function create(kind: string) {
  editing.value = undefined
  title.value = content.value = ''
  mode.value = kind
}
function actions(e: MouseEvent, row: Row) {
  if (edits || row.kind !== 'file' || busy.value) return
  fileActions(e, {
    name: row.name,
    url: url(row),
    size: row.size,
    locator: { thread: project ? '' : thread, project, path: path(row.name) },
    preview: () => edit(row),
  })
}
function edit(row: Row) {
  if (row.kind === 'dir') {
    folder.value = path(row.name)
    return
  }
  void perform(async () => {
    if ((row.size || 0) > 2000000) throw new Error('仅支持编辑 2 MB 以内的文本，请下载后查看')
    const b = await blob(url(row))
    const text = new TextDecoder('utf-8', { fatal: true }).decode(await b.arrayBuffer())
    if (text.includes('\0')) throw new Error('请选择 UTF-8 文本文件')
    editing.value = row
    title.value = row.name
    content.value = text
    mode.value = 'file'
  })
}
function save() {
  void perform(async () => {
    const name = title.value.trim()
    if (!name || name === '.' || name === '..' || /[\/\\:\x00]/.test(name)) throw new Error('请输入单个文件名')
    const target = path(name)
    if (mode.value === 'dir') await api(tree, { path: target, kind: 'dir' })
    else
      await api(
        files + 'content',
        { path: target, text: content.value, create: !editing.value, fingerprint: editing.value?.fingerprint },
        'PUT'
      )
    mode.value = ''
    await reload()
  })
}
function remove(row: Row) {
  void perform(async () => {
    if (
      !(await confirmAction(
        (project ? '从项目目录删除「' : '从当前对话的工作目录删除「') + row.name + '」？只能删除文件或空目录。'
      ))
    )
      return
    await api(tree + '?path=' + esc(path(row.name)) + '&fingerprint=' + esc(row.fingerprint), undefined, 'DELETE')
    await reload()
  })
}
function add() {
  const input = file.value
  if (!input?.files) return
  const chosen = Array.from(input.files)
  input.value = ''
  void perform(async () => {
    try {
      for (const f of chosen) {
        const data = new FormData()
        data.set('file', f)
        await upload(files + 'upload?path=' + esc(folder.value), data)
      }
    } finally {
      await reload()
    }
  })
}
</script>
<template>
  <div class="stack">
    <div class="tools">
      <template v-if="edits">
        <select aria-label="变更范围" v-model="scope" :disabled="busy">
          <option value="latest">最近修改文件的一轮</option>
          <option value="all">全部轮次</option>
        </select>
        <button :disabled="busy" @click="all">{{ opened.length ? '全部收起' : '全部展开' }}</button>
        <label class="check">
          <input v-model="hidden" type="checkbox" />
          隐藏无净变化文件
        </label>
      </template>
      <template v-else>
        <button v-if="folder" :disabled="busy" @click="folder = folder.split('/').slice(0, -1).join('/')">
          <ChevronUp :size="14" />
          上一级
        </button>
        <span class="hint">/{{ folder }}</span>
        <button class="secondary" :disabled="busy || !idle" @click="create('dir')">新建目录</button>
        <button class="secondary" :disabled="busy || !idle" @click="create('file')">新建文本</button>
        <input hidden ref="file" type="file" multiple @change="add" />
        <button class="secondary" :disabled="busy || !idle" @click="file?.click()">
          <Upload :size="14" />
          上传文件
        </button>
        <label class="check">
          <input type="checkbox" v-model="showHidden" :disabled="busy" />
          显示隐藏文件
        </label>
      </template>
      <button class="icon" :disabled="busy" title="刷新列表" @click="perform(reload)">
        <RefreshCw :size="14" />
      </button>
    </div>
    <input type="search" v-model.trim="filter" placeholder="筛选文件" />
    <p v-if="edits" class="hint">
      仅显示本对话目录中记录的工具操作。不同轮次间可能有手动修改，关联项目的变更请查看项目版本控制。
    </p>
    <p v-if="!visible.length" class="hint">{{ busy ? '读取中…' : '当前没有匹配的文件' }}</p>
    <p v-if="partial" class="hint">文件较多，仅显示部分结果。</p>
    <div v-for="row in visible" :key="row.path || row.name" class="stack entry">
      <div class="between">
        <button
          class="title"
          :disabled="busy"
          @contextmenu="actions($event, row)"
          @click="edits ? perform(() => toggle(row)) : edit(row)"
        >
          <Folder v-if="row.kind === 'dir'" :size="16" />
          <FileText v-else :size="16" />
          <span class="truncate">{{ row.path || row.name }}</span>
        </button>
        <span class="badge">{{ edits ? names[row.kind] : row.kind === 'dir' ? '目录' : bytes(row.size) }}</span>
        <button v-if="edits" class="icon" title="跳到对话" @click="emit('jump', row.message)">
          <ExternalLink :size="15" />
        </button>
        <template v-else>
          <button
            v-if="row.kind === 'file'"
            class="icon"
            title="文件操作"
            aria-haspopup="menu"
            @click="actions($event, row)"
          >
            <Ellipsis :size="15" />
          </button>
          <button v-if="row.kind === 'file'" class="icon" title="下载" @click="download(url(row), row.name)">
            <Download :size="14" />
          </button>
          <button class="danger icon" :disabled="busy || !idle" @click="remove(row)" title="删除">
            <Trash2 :size="14" />
          </button>
        </template>
      </div>
      <template v-if="edits && opened.includes(row.path) && changes[row.path]">
        <p v-if="row.interrupted" class="hint">两次工具操作之间还存在其他更改。</p>
        <p v-if="changes[row.path].untracked" class="hint">超过快照范围或文件不可读。</p>
        <DiffViewer v-else :ignore="ignore" :patch="changes[row.path]" @whitespace="whitespace" />
      </template>
    </div>
    <Dialog
      :title="editing ? '编辑文本' : mode === 'dir' ? '新建目录' : '新建文本'"
      v-if="mode"
      :width="680"
      @close="mode = ''"
    >
      <div class="stack">
        <input v-model="title" aria-label="名称" :disabled="!!editing" placeholder="名称" />
        <textarea
          v-if="mode === 'file'"
          class="mono"
          rows="16"
          aria-label="对话工作文件内容"
          v-model="content"
        ></textarea>
      </div>
      <template #footer>
        <button @click="mode = ''">取消</button>
        <button class="primary" :disabled="!idle || busy || !title.trim()" @click="save">保存</button>
      </template>
    </Dialog>
  </div>
</template>
<style scoped>
.entry {
  padding: 5px 0;
  border-bottom: 1px solid var(--border);
}
.title {
  flex: 1;
  min-width: 0;
  justify-content: flex-start;
}
.title svg {
  flex: none;
}
</style>
