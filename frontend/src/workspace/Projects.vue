<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  ChevronRight,
  Download,
  FileText,
  Folder,
  FolderOpen,
  FolderPlus,
  Link2Off,
  MessageSquare,
  MessagesSquare,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Trash2,
} from 'lucide-vue-next'
import { api, blob, blobURL, confirmAction, desktop, download, engine, navigate, notify, route } from '../api'
import { useLoad, useAction, id, date, bytes, esc, lines, errorText } from './common'
import Blank from './Blank.vue'
import Knowledge from './Knowledge.vue'
import Sheet from './Sheet.vue'
import SourceControl from './SourceControl.vue'
type Project = {
  id: string
  name: string
  instructions: string
  memoryMode: string
  archived: boolean
  updatedAt: number
  workingFolder?: string
  workingFolderDisplay?: string
  rootPath?: string
  sandboxWorkingFolder: boolean
  folderSkills: boolean
  mcpServerIds?: string[] | null
}
const root = '/api/chat/projects'
const projects = ref<Project[]>([]),
  threads = ref<any[]>([])
const selected = ref(route.params.project || ''),
  search = ref(''),
  archived = ref(false),
  page = ref('chat')
const current = computed(() => projects.value.find((x) => x.id === selected.value))
const prompt = ref(''),
  editing = ref(''),
  name = ref(''),
  memory = ref('default'),
  mcp = ref(''),
  folderSkills = ref(false)
const workingServer = ref(''),
  deleting = ref(false)
const shown = computed(() =>
  projects.value.filter(
    (p) =>
      p.archived === archived.value && (!search.value || p.name.toLowerCase().includes(search.value.toLowerCase()))
  )
)
const activeThreads = computed(() =>
  threads.value.filter((t) => t.projectId === selected.value && !t.archived && t.modelType !== 'model2')
)
const path = computed(() => root + '/' + esc(selected.value))
const tabs = { chat: '对话', files: '文件', sources: '资料与检索', git: '版本控制' }
const popup = ref(''),
  listing = ref<any>(),
  fileSearch = ref(''),
  filePath = ref(''),
  text = ref(''),
  image = ref(''),
  showHidden = ref(false),
  listError = ref('')
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [p, t] = await Promise.all([api(root + '?include_archived=true'), api('/api/chat/threads')])
  projects.value = p.projects
  threads.value = t.threads
  if (selected.value && !current.value) selected.value = ''
  if (selected.value && page.value === 'files') await browse('')
})
watch(
  () => route.key,
  () => {
    if (route.page !== 'projects') return
    selected.value = route.params.project || ''
    page.value = 'chat'
  }
)
function show(p?: Project) {
  navigate('projects', p ? { project: p.id } : {})
}
function edit(p?: Project) {
  editing.value = p?.id || ''
  name.value = p?.name || ''
  prompt.value = p?.instructions || ''
  memory.value = p?.memoryMode || 'default'
  mcp.value = (p?.mcpServerIds || []).join('\n')
  folderSkills.value = !!p?.folderSkills
  popup.value = 'edit'
}
function save() {
  if (!name.value.trim()) return
  perform(async () => {
    const now = Date.now()
    const settings = {
      name: name.value.trim(),
      instructions: prompt.value,
      memoryMode: memory.value,
      mcpServerIds: lines(mcp.value).length ? lines(mcp.value) : null,
      updatedAt: now,
    }
    const data = editing.value
      ? await api(
          root + '/' + esc(editing.value),
          {
            ...settings,
            ...(current.value?.workingFolder && current.value?.folderSkills !== folderSkills.value
              ? { folderSkills: folderSkills.value, folderSkillsFor: current.value.workingFolder }
              : {}),
          },
          'PATCH'
        )
      : await api(root, { ...settings, id: id(), createdAt: now })
    popup.value = ''
    await reload()
    if (!editing.value) show(data)
    notify('项目已保存')
  })
}
async function archive(p: Project) {
  await api(root + '/' + esc(p.id), { archived: !p.archived, updatedAt: Date.now() }, 'PATCH')
  notify(p.archived ? '项目已恢复' : '项目已归档')
  show()
  await reload()
}
async function remove() {
  if (!current.value) return
  if (
    !(await confirmAction(
      '永久删除「' +
        current.value.name +
        '」及项目中的对话和资料索引？' +
        (deleting.value ? '工作区文件也会被删除。' : '保留工作区文件。'),
      '删除项目？'
    ))
  )
    return
  await api(path.value + '?delete_files=' + deleting.value, undefined, 'DELETE')
  popup.value = ''
  show()
  await reload()
}
function attach() {
  perform(async () => {
    const local = !engine.value?.config.remote && engine.value?.platform !== 'windows'
    const lease = local ? await desktop().PickFolderGrant() : ''
    if (local && !lease) return
    if (!local && !workingServer.value) return
    await api(
      path.value + '/working-folder',
      local ? { nativePathLease: lease } : { serverPath: workingServer.value },
      'PUT'
    )
    popup.value = ''
    await reload()
  })
}
async function detach() {
  if (!(await confirmAction('取消关联后，项目恢复使用独立工作区，原目录中的文件不会删除。'))) return
  await api(path.value + '/working-folder', undefined, 'DELETE')
  await reload()
}
let ticket = 0
async function browse(dir: string, query = false) {
  const token = ++ticket
  const suffix = query && fileSearch.value ? '/search?q=' + esc(fileSearch.value) : '?path=' + esc(dir)
  if (!query) fileSearch.value = ''
  listError.value = ''
  try {
    const r = await api(path.value + '/files' + suffix + '&show_hidden=' + showHidden.value)
    if (token !== ticket) return
    listing.value = r.results
      ? { entries: r.results.map((x: any) => ({ ...x, kind: 'file' })), path: '', truncated: r.truncated }
      : r
  } catch (e) {
    listing.value = null
    listError.value = errorText(e)
  }
}
const fileLink = computed(() => path.value + '/files/content?path=' + esc(filePath.value))
async function openEntry(f: any) {
  const full = f.path || [listing.value.path, f.name].filter(Boolean).join('/')
  if (f.kind === 'dir') {
    browse(full)
    return
  }
  filePath.value = full
  image.value = text.value = ''
  if (/\.(jpe?g|png|gif|bmp|webp|avif)$/i.test(full)) image.value = blobURL(fileLink.value)
  else if ((f.size || 0) < 2e6) {
    const data = await (await blob(fileLink.value)).text()
    text.value = data.includes('\0') ? '二进制文件，请下载后查看。' : data
  } else text.value = '文件较大，请下载后查看。'
  popup.value = 'file'
}
function chooseTab(key: string) {
  page.value = key
  if (key === 'files') browse('')
}
</script>
<template>
  <div class="page space">
    <div v-if="error" class="failure">{{ error }}</div>
    <template v-if="!current">
      <div class="page-head">
        <div>
          <h1>项目</h1>
          <p>用独立的工作目录、知识来源和指令组织对话。</p>
        </div>
        <button class="primary" @click="edit()">
          <FolderPlus :size="16" />
          新建项目
        </button>
      </div>
      <div class="tabs-row">
        <button :class="{ active: !archived }" @click="archived = false">我的项目</button>
        <button :class="{ active: archived }" @click="archived = true">已归档</button>
      </div>
      <div class="tools">
        <input v-model.trim="search" type="search" placeholder="查找项目" />
        <button class="icon" title="刷新" @click="reload">
          <RefreshCw :class="{ spin: loading }" :size="15" />
        </button>
      </div>
      <div class="grid3 spaced" v-if="shown.length">
        <button class="panel tile" v-for="p in shown" :key="p.id" @click="show(p)">
          <span class="between">
            <Folder :size="24" />
            <ChevronRight :size="15" />
          </span>
          <b class="truncate">{{ p.name }}</b>
          <span class="truncate hint">{{ p.workingFolderDisplay || p.instructions || '独立工作区' }}</span>
          <span class="between hint">
            <span>
              {{ threads.filter((t) => t.projectId === p.id && t.modelType !== 'model2').length }} 个对话
            </span>
            <span>{{ date(p.updatedAt) }}</span>
          </span>
        </button>
      </div>
      <Blank
        v-else
        :title="archived ? '没有归档项目' : search ? '没有匹配项目' : '创建一个新项目'"
        :icon="FolderOpen"
        :loading="loading"
      >
        <button v-if="!archived && !search" class="secondary" @click="edit()">
          <Plus :size="15" />
          新建项目
        </button>
      </Blank>
    </template>
    <template v-else>
      <div class="page-head">
        <div class="row fill">
          <button class="icon" title="所有项目" @click="show()"><ArrowLeft :size="18" /></button>
          <h1 class="truncate">{{ current.name }}</h1>
          <span v-if="current.archived" class="badge">已归档</span>
        </div>
        <div class="row">
          <button class="icon" @click="edit(current)" title="编辑项目"><Pencil :size="16" /></button>
          <button class="icon" @click="archive(current)" :title="current.archived ? '恢复项目' : '归档项目'">
            <ArchiveRestore v-if="current.archived" :size="16" />
            <Archive v-else :size="16" />
          </button>
          <button
            class="icon danger"
            @click="
              () => {
                popup = 'delete'
                deleting = false
              }
            "
            title="删除项目"
          >
            <Trash2 :size="16" />
          </button>
          <button
            class="primary"
            @click="navigate('chat', { new: '1', project: selected })"
            :disabled="current.archived"
          >
            <Plus :size="15" />
            项目对话
          </button>
        </div>
      </div>
      <div class="tabs-row">
        <button v-for="(label, k) of tabs" :key="k" :class="{ active: page === k }" @click="chooseTab(k)">
          {{ label }}
        </button>
      </div>
      <template v-if="page === 'chat'">
        <div v-if="current.instructions" class="callout instructions">{{ current.instructions }}</div>
        <div class="list panel spaced" v-if="activeThreads.length">
          <div v-for="t in activeThreads" :key="t.id" class="between">
            <button class="row fill subject" @click="navigate('chat', { thread: t.id })">
              <MessageSquare :size="16" />
              <span class="truncate">{{ t.title }}</span>
            </button>
            <span class="hint">{{ date(t.updatedAt || t.createdAt) }}</span>
          </div>
        </div>
        <Blank
          v-else
          title="项目中还没有对话"
          :icon="MessagesSquare"
          info="新对话会使用项目指令，并能检索项目资料。"
        />
      </template>
      <div class="stack" v-if="page === 'files'">
        <div class="panel between">
          <div class="fill">
            <h3>{{ current.workingFolder ? '关联工作目录' : '项目工作区' }}</h3>
            <p class="hint">{{ listing?.root || current.workingFolderDisplay || current.rootPath }}</p>
          </div>
          <button class="secondary" v-if="current.workingFolder" @click="detach">
            <Link2Off :size="14" />
            取消关联
          </button>
          <button
            class="secondary"
            @click="
              () => {
                workingServer = ''
                popup = 'attach'
              }
            "
          >
            <FolderOpen :size="14" />
            关联目录
          </button>
        </div>
        <div class="tools">
          <button v-if="listing?.path" @click="browse(listing.path.split('/').slice(0, -1).join('/'))">
            <ArrowLeft :size="15" />
            上一级
          </button>
          <input
            type="search"
            v-model.trim="fileSearch"
            placeholder="搜索文件"
            @keydown.enter="browse('', true)"
            @search="browse('', true)"
          />
          <button class="icon" @click="browse('', true)" title="查找文件"><Search :size="16" /></button>
          <label class="check">
            <input type="checkbox" v-model="showHidden" @change="browse(listing?.path || '', !!fileSearch)" />
            隐藏文件
          </label>
          <div class="fill" />
          <button class="icon" @click="browse(listing?.path || '')" title="刷新"><RefreshCw :size="15" /></button>
        </div>
        <p v-if="listError" class="failure">{{ listError }}</p>
        <div v-else-if="listing?.entries?.length" class="panel list">
          <div class="between" v-for="f in listing.entries" :key="f.path || f.name">
            <button class="subject fill" @click="openEntry(f)">
              <Folder :size="16" v-if="f.kind === 'dir'" />
              <FileText :size="16" v-else />
              <span class="truncate">{{ f.path || f.name }}</span>
            </button>
            <span class="hint">{{ bytes(f.size) }}</span>
          </div>
          <p v-if="listing.truncated" class="hint">仅显示部分结果，请缩小查找范围。</p>
        </div>
        <Blank v-else title="没有可显示的文件" :icon="Folder" />
      </div>
      <Knowledge v-if="page === 'sources'" :key="selected" :project="selected" />
      <SourceControl v-if="page === 'git'" :key="selected" :path="path" @refresh="reload" />
    </template>

    <Sheet v-if="popup === 'edit'" :title="editing ? '编辑项目' : '新建项目'" :busy="busy" @close="popup = ''">
      <form class="stack" @submit.prevent="save">
        <label>
          项目名称
          <input v-model="name" required autofocus placeholder="例如 课程助手" />
        </label>
        <label>
          项目指令
          <textarea rows="5" v-model="prompt" placeholder="适用于所有项目对话的背景和要求"></textarea>
        </label>
        <label>
          记忆范围
          <select v-model="memory">
            <option value="default">使用默认设置</option>
            <option value="project_only">仅当前项目</option>
            <option value="off">关闭</option>
          </select>
        </label>
        <details>
          <summary>项目工具</summary>
          <div class="stack">
            <label>
              MCP 服务器 ID
              <textarea v-model="mcp" rows="2" placeholder="每行一个，留空使用默认值"></textarea>
            </label>
            <label class="check" v-if="editing && current?.workingFolder">
              <input type="checkbox" v-model="folderSkills" />
              允许使用工作目录中的技能
            </label>
          </div>
        </details>
        <div class="end"><button class="primary" :disabled="!name.trim() || busy">保存</button></div>
      </form>
    </Sheet>
    <Sheet v-if="popup === 'attach'" title="关联工作目录" :busy="busy" @close="popup = ''">
      <div class="stack">
        <p>项目中的工具可按其权限访问所选文件夹。请只选择与此项目相关的目录。</p>
        <label v-if="engine?.config.remote || engine?.platform === 'windows'">
          服务端路径
          <input v-model="workingServer" placeholder="输入服务器可访问的目录" />
        </label>
      </div>
      <template #footer><button class="primary" @click="attach" :disabled="busy">选择并关联</button></template>
    </Sheet>
    <Sheet v-if="popup === 'delete'" title="删除项目" @close="popup = ''">
      <div class="stack">
        <p>项目中的对话及知识索引也会被删除。若希望保留这些记录，可以归档项目。</p>
        <label class="check">
          <input type="checkbox" v-model="deleting" />
          同时删除项目工作区文件
        </label>
      </div>
      <template #footer>
        <button class="secondary" @click="popup = ''">取消</button>
        <button class="danger" @click="remove">删除项目</button>
      </template>
    </Sheet>
    <Sheet v-if="popup === 'file'" :title="filePath" :width="770" @close="popup = ''">
      <img class="file-image" :src="image" v-if="image" alt="文件预览" />
      <pre v-else class="code">{{ text }}</pre>
      <template #footer>
        <button class="secondary" @click="download(fileLink, filePath.split('/').pop()!)">
          <Download :size="15" />
          保存文件
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
.tile {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  justify-items: start;
  gap: 7px;
  text-align: left;
  padding: 18px;
}
.tile .between {
  width: 100%;
}
.tile .between:first-child {
  color: var(--accent);
  margin-bottom: 9px;
}
.tile .truncate {
  width: 100%;
}
.tile:hover:not(:disabled) {
  border-color: var(--accent);
  background: var(--surface);
}
.tile b {
  font-size: 16px;
}
.tile .between:last-child {
  margin-top: 12px;
}
.subject {
  justify-content: flex-start;
  padding-block: 4px;
}
.instructions {
  white-space: pre-wrap;
  max-height: 20vh;
  overflow: auto;
}
.file-image {
  max-width: 100%;
  max-height: 56vh;
  display: block;
  margin: auto;
}
</style>
