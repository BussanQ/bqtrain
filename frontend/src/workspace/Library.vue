<script setup lang="ts">
import { fileActions } from '../chat/resourceMenu'
import { openPicture } from '../chat/pictures'
import { label as translateUI } from '../words'
import { browserMode, user } from '../web'
import { computed, ref, watch } from 'vue'
import {
  ArrowUp,
  BookOpenText,
  Check,
  Copy,
  Download,
  File,
  FileAudio,
  FileImage,
  FileText,
  FileVideo,
  Folder,
  FolderPlus,
  FolderOpen,
  HardDrive,
  Library,
  LoaderCircle,
  MoreHorizontal,
  Pencil,
  RefreshCw,
  Star,
  Trash2,
  UploadCloud,
} from 'lucide-vue-next'
import {
  api,
  blob,
  blobURL,
  confirmAction,
  desktop,
  download,
  nativeOwner,
  navigate,
  route,
  notify,
  pick,
  upload,
} from '../api'
import { esc, date, bytes, useLoad, useAction, errorText } from './common'
import Blank from './Blank.vue'
import Sheet from './Sheet.vue'

interface Item {
  id: string
  name: string
  fileName: string
  sizeBytes: number
  source: string
  fileUrl?: string
  folderId?: string | null
  favorite: boolean
  contentType: string
  createdAt: number
  updatedAt: number
  threadId?: string
  projectId?: string
  runId?: string
  fingerprint?: string
}
type Group = { name: string; id: string; parentId: string | null }
const base = '/api/library'
const items = ref<Item[]>([]),
  folders = ref<Group[]>([]),
  unavailable = ref<string[]>([]),
  disk = ref<any>()
const scope = ref('all'),
  dir = ref<string | null>(null),
  filter = ref(''),
  sort = ref('recent')
const popup = ref(''),
  chosen = ref<Item>(),
  content = ref(''),
  encoding = ref('utf-8'),
  saved = ref(''),
  media = ref(''),
  previewLoading = ref(false),
  previewError = ref('')
const name = ref(''),
  target = ref<string | null>(null),
  project = ref(''),
  projects = ref<any[]>([]),
  places = ref<any[]>([])
const folder = ref<Group>(),
  drag = ref(false),
  input = ref<HTMLInputElement>()
const { busy, perform } = useAction()
const { loading, reload, error } = useLoad(async () => {
  const data = await api(base)
  items.value = data.items || []
  folders.value = data.folders || []
  unavailable.value = data.unavailable || []
  disk.value = data.disk
  if (dir.value && !folders.value.some((f) => f.id === dir.value)) dir.value = null
})
const tabs: Record<string, string> = {
  all: '全部资源',
  favorite: '收藏',
  uploaded: '已上传文件',
  doc: '文档',
  image: '图片',
  audio: '音频',
  video: '视频',
  model: '模型',
}
const source: Record<string, string> = {
  uploaded: '上传文件',
  upload: '上传文件',
  dataset: '数据集',
  attachment: '对话附件',
  image: '图片',
  video: '视频',
  audio: '音频',
  model: '模型',
  sandbox: '工作文件',
  training: '训练产物',
  exported: '导出文件',
}
const locationNames: Record<string, string> = {
  uploads: '上传文件',
  images: '图片',
  videos: '视频',
  audio: '音频',
  fineTunes: '训练产物',
  exports: '导出模型',
}
function kind(item: Item) {
  const type = item.contentType?.split('/')[0]
  if (['audio', 'image', 'video'].includes(type)) return type
  if (item.id.startsWith('model:') || /\.(safetensors|gguf)$/i.test(item.fileName)) return 'model'
  return 'doc'
}
const icon = (item: Item) =>
  ({ image: FileImage, audio: FileAudio, video: FileVideo, doc: FileText, model: File })[kind(item)]
const isText = (item: Item) =>
  item.contentType?.startsWith('text/') ||
  /\.(jsonl?|md|csv|txt|log|toml|yml|yaml|py|ts|css|js|rst|xml)$/i.test(item.fileName)
const path = (item: Item) => base + '/items/download?id=' + esc(item.id)
const breadcrumb = computed(() => {
  const result: Group[] = []
  let up = dir.value
  while (up && result.length <= folders.value.length) {
    const f = folders.value.find((x) => x.id === up)
    if (!f) break
    result.unshift(f)
    up = f.parentId
  }
  return result
})
const subfolders = computed(() =>
  folders.value.filter((f) =>
    filter.value
      ? f.name.toLowerCase().includes(filter.value.toLowerCase())
      : scope.value === 'all' && f.parentId === dir.value
  )
)
const visible = computed(() =>
  items.value
    .filter((item) => {
      if (scope.value === 'favorite' && !item.favorite) return false
      if (scope.value === 'uploaded' && !['uploaded', 'upload'].includes(item.source)) return false
      if (!['all', 'favorite', 'uploaded'].includes(scope.value) && kind(item) !== scope.value) return false
      if (filter.value) return (item.name + ' ' + item.fileName).toLowerCase().includes(filter.value.toLowerCase())
      return scope.value !== 'all' || (item.folderId || null) === dir.value
    })
    .sort((a, b) =>
      sort.value === 'recent'
        ? b.updatedAt - a.updatedAt
        : sort.value === 'name'
          ? a.name.localeCompare(b.name)
          : b.sizeBytes - a.sizeBytes
    )
)
function enter(id: string | null) {
  scope.value = 'all'
  dir.value = id
  filter.value = ''
}
function editFolder(f?: Group) {
  folder.value = f
  name.value = f?.name || ''
  target.value = f ? f.parentId : dir.value
  popup.value = 'folder'
}
function submitFolder() {
  if (!name.value.trim()) return
  perform(async () => {
    await api(
      base + '/folders' + (folder.value ? '/' + esc(folder.value.id) : ''),
      { name: name.value.trim(), parentId: target.value },
      folder.value ? 'PATCH' : 'POST'
    )
    popup.value = ''
    await reload()
  })
}
async function removeFolder() {
  const f = folder.value
  if (
    !f ||
    !(await confirmAction(
      '删除资源文件夹「' + f.name + '」？' + (nativeOwner() ? '其中的资源和子文件夹会移到上级目录。' : '')
    ))
  )
    return
  await api(base + '/folders/' + esc(f.id), undefined, 'DELETE')
  popup.value = ''
  await reload()
}
function add(files?: FileList | null) {
  if (!files?.length) return
  const form = new FormData()
  Array.from(files).forEach((file) => form.append('files', file))
  if (dir.value) form.append('folderId', dir.value)
  perform(async () => {
    const result = await upload(base + '/uploads', form)
    notify('已上传 ' + result.ids.length + ' 个文件')
    enter(dir.value)
    await reload()
  })
  if (input.value) input.value.value = ''
}
function drop(e: DragEvent) {
  drag.value = false
  add(e.dataTransfer?.files)
}
async function patch(it: Item, changes: Record<string, unknown>) {
  await api(base + '/items', { id: it.id, ...changes }, 'PATCH')
  await reload()
}
function editItem(it: Item) {
  chosen.value = it
  name.value = it.name
  target.value = it.folderId ?? null
  project.value = ''
  popup.value = 'edit'
  api('/api/chat/projects')
    .then((d) => (projects.value = d.projects || []))
    .catch(() => (projects.value = []))
}
function saveItem() {
  const it = chosen.value
  if (!it || !name.value.trim()) return
  perform(async () => {
    await patch(it, { name: name.value.trim(), folderId: target.value })
    popup.value = ''
    notify('资源信息已保存')
  })
}
async function remove(it: Item) {
  const message =
    nativeOwner() && it.source === 'attachment'
      ? '将从原对话移除附件「' + it.name + '」。'
      : '将删除「' + it.name + '」对应的资源及文件。'
  if (!(await confirmAction(message + '此操作不可撤销。', '删除资源？'))) return
  await api(base + '/items/delete', { id: it.id, fingerprint: it.fingerprint })
  popup.value = ''
  await reload()
}
async function toProject() {
  if (!project.value || !chosen.value) return
  const p = projects.value.find((entry) => entry.id === project.value)
  if (
    nativeOwner() &&
    p?.workingFolder &&
    !(await confirmAction('文件将写入项目「' + p.name + '」关联的目录 ' + p.workingFolder + '。继续复制？'))
  )
    return
  const result = await api(base + '/items/project', { id: chosen.value.id, projectId: project.value })
  notify(result?.already ? '项目中已存在该副本' : '已复制到项目')
  popup.value = ''
  await reload()
}
let previewId = 0
async function preview(it: Item) {
  const token = ++previewId
  chosen.value = it
  content.value = ''
  saved.value = ''
  media.value = ''
  previewError.value = ''
  previewLoading.value = true
  popup.value = 'preview'
  api(base + '/items/opened', { id: it.id }).catch(() => {})
  try {
    if (isText(it) && it.sizeBytes <= 5000000) {
      const data = await (await blob(it.fileUrl || path(it))).arrayBuffer()
      if (token !== previewId) return
      if (data.byteLength > 5000000) throw new Error('文件较大，请下载后查看。')
      try {
        const prefix = new Uint8Array(data, 0, Math.min(data.byteLength, 2))
        encoding.value =
          prefix[0] === 0xff && prefix[1] === 0xfe
            ? 'utf-16le'
            : prefix[0] === 0xfe && prefix[1] === 0xff
              ? 'utf-16be'
              : 'utf-8'
        const value = new TextDecoder(encoding.value, {
          fatal: true,
          ignoreBOM: encoding.value === 'utf-8',
        }).decode(data)
        if (value.includes('\0')) throw new Error()
        content.value = saved.value = value
      } catch {
        throw new Error('二进制或无法识别编码的文件，请下载后查看。')
      }
    } else if (['audio', 'video', 'image'].includes(kind(it)))
      media.value = blobURL(base + '/items/stream?id=' + esc(it.id))
    else previewError.value = '此文件请下载后在本地打开。'
  } catch (e) {
    if (token === previewId) previewError.value = errorText(e)
  } finally {
    if (token === previewId) previewLoading.value = false
  }
}
async function closePreview() {
  if (saved.value !== content.value && !(await confirmAction('放弃对文件的未保存修改？'))) return
  previewId++
  popup.value = ''
  media.value = ''
}
function saveContent() {
  const item = chosen.value
  if (!item?.id.startsWith('upload:') || previewLoading.value || previewError.value) return
  const file = item.id.split(':')[1]
  perform(async () => {
    const text = saved.value.includes('\r\n') ? content.value.replace(/\r?\n/g, '\r\n') : content.value
    const result = await api(
      base + '/uploads/' + esc(file) + '/text',
      {
        text,
        ...(encoding.value !== 'utf-8' ? { encoding: encoding.value } : {}),
        ...(nativeOwner() ? { fingerprint: item.fingerprint } : {}),
      },
      'PUT'
    )
    saved.value = content.value = text
    if (result?.fingerprint) item.fingerprint = result.fingerprint
    if (result?.sizeBytes != null) item.sizeBytes = result.sizeBytes
    notify('已保存文件')
    await reload()
  })
}
async function locations() {
  places.value = (await api(base + '/locations')).locations
  popup.value = 'places'
}
function moveLocation(place: any, reset = false) {
  perform(async () => {
    let params
    if (nativeOwner() && !reset) {
      if (
        !(await confirmAction(
          '将把现有的' + (locationNames[place.key] || '资源') + '移到所选目录下的专用子目录。继续选择？'
        ))
      )
        return
      const lease = await desktop().PickWorkspaceFolder()
      if (!lease) return
      params = { nativePathLease: lease }
    } else {
      const path = reset ? null : await pick('directory', '选择存储目录')
      if (!reset && !path) return
      if (!(await confirmAction('该类型的现有文件也会随迁到' + (path || '默认目录') + '。继续移动？'))) return
      params = { path }
    }
    const result = await api(base + '/locations/move', { key: place.key, ...params })
    await locations()
    await reload()
    if (result?.leftBehind) notify('新位置已启用。部分原文件仍保留在 ' + result.leftBehind, 'error')
    else notify('位置已更新')
  })
}
watch(scope, () => (dir.value = null), { flush: 'sync' })
watch(
  () => route.key,
  () => {
    if (route.page === 'library' && route.params.scope === 'uploaded') {
      scope.value = 'uploaded'
      filter.value = ''
      dir.value = null
    }
  },
  { immediate: true }
)
</script>
<template>
  <div class="space page lib" @dragover.prevent="drag = true" @dragleave.self="drag = false" @drop.prevent="drop">
    <div class="page-head">
      <div>
        <h1>资源库</h1>
        <p>{{ items.length }} 项资源 · 磁盘可用 {{ bytes(disk?.freeBytes) }}</p>
      </div>
      <div class="tools">
        <button v-if="user?.owner !== false" class="icon" @click="perform(locations)" title="存储位置">
          <HardDrive :size="17" />
        </button>
        <button class="secondary" @click="navigate('knowledge')">
          <BookOpenText :size="15" />
          知识库
        </button>
        <button class="secondary" @click="editFolder()">
          <FolderPlus :size="15" />
          新建文件夹
        </button>
        <button class="primary" :disabled="busy" @click="input?.click()">
          <LoaderCircle v-if="busy" class="spin" :size="15" />
          <UploadCloud v-else :size="16" />
          上传文件
        </button>
        <input hidden multiple type="file" ref="input" @change="add(input?.files)" />
      </div>
    </div>
    <nav class="tabs-row">
      <button v-for="(label, k) in tabs" :key="k" :class="{ active: k === scope }" @click="scope = k">
        {{ translateUI(label) }}
      </button>
    </nav>
    <div class="tools">
      <button v-if="dir" class="icon" title="上一级" @click="enter(breadcrumb.at(-1)?.parentId || null)">
        <ArrowUp :size="16" />
      </button>
      <button v-if="dir" @click="enter(null)">根目录</button>
      <button v-for="f in breadcrumb" :key="f.id" @click="enter(f.id)">/ {{ f.name }}</button>
      <input v-model.trim="filter" type="search" placeholder="查找资源与文件夹" />
      <div class="fill" />
      <select v-model="sort">
        <option value="recent">最近更新</option>
        <option value="name">名称</option>
        <option value="size">文件大小</option>
      </select>
      <button class="icon" @click="reload" title="刷新列表">
        <RefreshCw :size="15" :class="{ spin: loading }" />
      </button>
    </div>
    <div v-if="error" class="failure">{{ error }}</div>
    <p v-if="unavailable.length" class="failure">
      暂时无法读取{{ unavailable.map((key) => translateUI(source[key] || key)).join('、') }}。请检查存储位置。
    </p>
    <div class="grid3 spaced" v-if="subfolders.length">
      <div class="folder between" v-for="f in subfolders" :key="f.id">
        <button class="fill" @click="enter(f.id)">
          <Folder :size="19" />
          <span class="truncate">{{ f.name }}</span>
        </button>
        <button class="icon" title="管理文件夹" @click="editFolder(f)"><MoreHorizontal :size="15" /></button>
      </div>
    </div>
    <div v-if="visible.length" class="table-wrap spaced">
      <table>
        <thead>
          <tr>
            <th>名称</th>
            <th>来源</th>
            <th>大小</th>
            <th>更新时间</th>
            <th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="it in visible" :key="it.id" @dblclick="preview(it)">
            <td>
              <button
                class="item"
                @contextmenu="
                  fileActions($event, {
                    name: it.fileName,
                    size: it.sizeBytes,
                    url: path(it),
                    contentType: it.contentType,
                    preview: () => void preview(it),
                  })
                "
                @click="preview(it)"
                :title="it.name"
              >
                <img
                  v-if="kind(it) === 'image'"
                  :src="blobURL(base + '/items/thumbnail?id=' + esc(it.id))"
                  alt=""
                  loading="lazy"
                />
                <component v-else :is="icon(it)" :size="18" />
                <span class="truncate">{{ it.name }}</span>
              </button>
            </td>
            <td>
              <span class="badge">{{ translateUI(source[it.source] || it.source) }}</span>
            </td>
            <td>{{ bytes(it.sizeBytes) }}</td>
            <td class="hint">{{ date(it.updatedAt) }}</td>
            <td>
              <div class="end">
                <button
                  class="icon"
                  :class="{ warning: it.favorite }"
                  title="收藏"
                  :disabled="busy"
                  @click="perform(() => patch(it, { favorite: !it.favorite }))"
                >
                  <Star :size="15" :fill="it.favorite ? 'currentColor' : 'none'" />
                </button>
                <button class="icon" title="下载" @click="download(path(it), it.fileName)">
                  <Download :size="15" />
                </button>
                <button class="icon" title="管理资源" @click="editItem(it)"><MoreHorizontal :size="16" /></button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
    <Blank
      v-if="!subfolders.length && !visible.length"
      :loading="loading"
      :icon="Library"
      :title="filter ? '没有找到资源' : '这里还没有资源'"
      info="可以将文件拖到这里，或上传文件。聊天附件、生成的媒体和训练产物也会出现在这里。"
    />
    <div v-if="drag" class="drop" @dragleave="drag = false">
      <UploadCloud :size="32" />
      松开以上传文件
    </div>

    <Sheet
      v-if="popup === 'folder'"
      :title="folder ? '管理文件夹' : '新建文件夹'"
      :busy="busy"
      @close="popup = ''"
    >
      <div class="stack">
        <label>
          名称
          <input v-model="name" autofocus maxlength="255" @keydown.enter="submitFolder" />
        </label>
        <label>
          上级目录
          <select v-model="target">
            <option :value="null">根目录</option>
            <option v-for="f in folders.filter((x) => x.id !== folder?.id)" :key="f.id" :value="f.id">
              {{ f.name }}
            </option>
          </select>
        </label>
      </div>
      <template #footer>
        <button v-if="folder" class="danger" :disabled="busy" @click="perform(removeFolder)">删除文件夹</button>
        <button class="primary" :disabled="busy || !name.trim()" @click="submitFolder">保存</button>
      </template>
    </Sheet>
    <Sheet v-if="popup === 'edit' && chosen" title="管理资源" :busy="busy" @close="popup = ''">
      <div class="stack">
        <label>
          显示名称
          <input v-model="name" maxlength="255" />
        </label>
        <label>
          所属目录
          <select v-model="target">
            <option :value="null">根目录</option>
            <option v-for="f in folders" :key="f.id" :value="f.id">{{ f.name }}</option>
          </select>
        </label>
        <div class="tools" v-if="projects.length">
          <select v-model="project">
            <option value="">选择项目</option>
            <option v-for="p in projects" :key="p.id" :value="p.id">{{ p.name }}</option>
          </select>
          <button class="secondary" :disabled="busy || !project" @click="perform(toProject)">
            <Copy :size="14" />
            复制到项目
          </button>
        </div>
        <div class="tools">
          <button v-if="chosen.threadId" @click="navigate('chat', { thread: chosen.threadId })">转到对话</button>
          <button v-if="chosen.runId" @click="navigate('runs', { run: chosen.runId })">训练记录</button>
          <button v-if="chosen.projectId" @click="navigate('projects', { project: chosen.projectId })">
            转到项目
          </button>
          <button v-if="nativeOwner() && chosen.source === 'dataset'" @click="navigate('data')">管理数据集</button>
          <button v-if="nativeOwner() && chosen.id.startsWith('model:')" @click="navigate('models')">
            管理模型
          </button>
          <button
            v-if="!browserMode && (!nativeOwner() || chosen.source !== 'attachment')"
            @click="perform(() => api(base + '/items/reveal', { id: chosen!.id }))"
          >
            <FolderOpen :size="15" />
            在文件管理器中显示
          </button>
        </div>
      </div>
      <template #footer>
        <button
          v-if="!nativeOwner() || (!chosen.id.startsWith('model:') && chosen.source !== 'dataset')"
          class="danger"
          :disabled="busy"
          @click="perform(() => remove(chosen!))"
        >
          <Trash2 :size="15" />
          删除资源
        </button>
        <div class="fill" />
        <button class="primary" :disabled="busy || !name.trim()" @click="saveItem">保存</button>
      </template>
    </Sheet>
    <Sheet
      v-if="popup === 'preview' && chosen"
      :title="chosen.name"
      :width="780"
      :busy="busy"
      @close="closePreview"
    >
      <div class="stack">
        <div class="hint">{{ chosen.contentType }} · {{ bytes(chosen.sizeBytes) }}</div>
        <p v-if="previewLoading" class="hint">正在读取文件…</p>
        <div v-else-if="previewError" class="callout">{{ previewError }}</div>
        <template v-else-if="media">
          <img
            class="preview"
            v-if="kind(chosen) === 'image'"
            :src="media"
            alt="资源预览"
            :data-path="path(chosen)"
            :data-name="chosen.fileName"
            data-picture
            tabindex="0"
            role="button"
            @click="openPicture($event)"
            @keydown.enter="openPicture($event)"
            @keydown.space="openPicture($event)"
          />
          <video v-else-if="kind(chosen) === 'video'" controls :src="media" class="preview" />
          <audio v-else controls :src="media" />
        </template>
        <textarea
          v-else-if="isText(chosen)"
          v-model="content"
          class="mono"
          rows="16"
          :readonly="busy || !chosen.id.startsWith('upload:')"
        ></textarea>
      </div>
      <template #footer>
        <button class="secondary" @click="download(path(chosen), chosen.fileName)">
          <Download :size="15" />
          下载文件
        </button>
        <button v-if="content !== saved" class="primary" :disabled="busy" @click="saveContent">
          <Check :size="15" />
          保存修改
        </button>
      </template>
    </Sheet>
    <Sheet v-if="popup === 'places'" title="存储位置" :width="720" :busy="busy" @close="popup = ''">
      <div class="list">
        <div class="between" v-for="p in places" :key="p.key">
          <div class="fill">
            <b>{{ locationNames[p.key] || p.key }}</b>
            <p class="hint">{{ p.path }}</p>
            <p class="failure" v-if="p.available === false">请确保原存储卷已连接。</p>
          </div>
          <button
            class="icon"
            title="打开目录"
            @click="perform(() => api(base + '/locations/reveal', { key: p.key }))"
          >
            <FolderOpen :size="16" />
          </button>
          <button class="icon" title="移动" v-if="p.movable" @click="moveLocation(p)" :disabled="busy">
            <Pencil :size="15" />
          </button>
          <button v-if="p.custom && p.movable" @click="moveLocation(p, true)" :disabled="busy">恢复默认</button>
        </div>
      </div>
    </Sheet>
  </div>
</template>
<style scoped>
.lib {
  min-height: 100%;
}
.folder {
  padding: 6px 10px 6px 5px;
  border-radius: 11px;
  background: var(--surface);
  border: 1px solid var(--border);
}
.folder .fill,
.item {
  justify-content: flex-start;
  min-width: 0;
  gap: 10px;
}
.folder .fill svg,
.item svg {
  color: var(--accent);
}
.item {
  max-width: 35cqw;
  padding: 5px 6px;
  font-size: 13px;
}
.item img {
  height: 28px;
  width: 28px;
  border-radius: 6px;
  object-fit: cover;
}
td {
  padding: 9px 11px;
}
.drop {
  position: fixed;
  inset: 10px;
  background: var(--tint);
  z-index: 30;
  border: 2px dashed var(--accent);
  border-radius: 13px;
  display: grid;
  place-content: center;
  justify-items: center;
  gap: 15px;
  color: var(--accent);
}
.preview {
  display: block;
  max-width: 100%;
  max-height: 58vh;
  margin: auto;
  object-fit: contain;
}
</style>
