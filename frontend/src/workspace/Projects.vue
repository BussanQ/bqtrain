<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowLeft,
  Brain,
  Download,
  FilePlus2,
  FileText,
  Folder,
  FolderOpen,
  FolderPlus,
  Pin,
  Link2Off,
  MessageSquare,
  MessagesSquare,
  Pencil,
  Plus,
  RefreshCw,
  Search,
  Trash2,
  Upload,
} from 'lucide-vue-next'
import {
  api,
  blob,
  blobURL,
  confirmAction,
  desktop,
  download,
  engine,
  nativeOwner,
  navigate,
  notify,
  route,
} from '../api'
import { useLoad, useAction, id, date, bytes, esc, lines, errorText } from './common'
import Blank from './Blank.vue'
import Knowledge from './Knowledge.vue'
import Sheet from './Sheet.vue'
import ProjectIndex from './ProjectIndex.vue'
import ProjectExport from './ProjectExport.vue'
import SourceControl from './SourceControl.vue'
type Project = {
  id: string
  name: string
  instructions: string
  memoryMode: 'default' | 'project_only' | 'off'
  archived: boolean
  updatedAt: number
  createdAt: number
  workingFolder?: string
  workingFolderDisplay?: string
  workingFolderStatus?: string
  worktree?: boolean
  canDeleteFiles?: boolean
  rootPath?: string
  sandboxWorkingFolder: boolean
  folderSkills: boolean
  mcpServerIds?: string[] | null
}
const root = '/api/chat/projects'
const projects = ref<Project[]>([]),
  threads = ref<any[]>([])
const selected = ref(route.params.project || ''),
  groups = ref<{ name: string; parentId: string | null; id: string; version: string }[]>([]),
  groupId = ref(''),
  pinned = ref<string[]>([]),
  page = ref(route.params.tab === 'git' ? 'git' : 'chat')
const current = computed(() => projects.value.find((x) => x.id === selected.value))
const prompt = ref(''),
  editing = ref(''),
  name = ref(''),
  memory = ref('default'),
  mcp = ref(''),
  disableMCP = ref(false),
  filePermission = ref(false),
  folderSkills = ref(false)
const workingServer = ref(''),
  deleting = ref(false)
const memoryScope = ref('project'),
  memoryText = ref(''),
  memoryOriginal = ref(''),
  memoryRevision = ref('')
const activeThreads = computed(() =>
  threads.value
    .filter((t) => t.projectId === selected.value && !t.archived && t.modelType !== 'model2')
    .sort((a, b) => Number(isPinned(b)) - Number(isPinned(a)))
)
const isPinned = (thread: any) => pinned.value.includes(thread.pairId || thread.id)
function pinThread(t: any) {
  perform(async () => {
    const key = t.pairId || t.id
    const next = isPinned(t) ? pinned.value.filter((id) => id !== key) : [key, ...pinned.value]
    await api('/api/chat/settings', { pinnedChatIds: next }, 'PUT')
    pinned.value = next
  })
}
function threadAction(t: any, action: string) {
  perform(async () => {
    const update = action === 'read' ? (t.unread ? 'read' : 'unread') : action === 'unfile' ? 'move' : 'archive'
    await api(
      '/api/chat/threads',
      { ids: [t.id], action: update, projectId: action === 'unfile' ? null : undefined },
      'PATCH'
    )
    await reload()
  })
}
const path = computed(() => root + '/' + esc(selected.value))
const writable = computed(() => nativeOwner() && !!current.value && !current.value.archived)
const localPicker = computed(() => nativeOwner() || engine.value?.platform !== 'windows')
const tabs = { chat: '对话', files: '文件', sources: '资料与检索', git: '版本控制' }
const popup = ref(''),
  listing = ref<any>(),
  fileSearch = ref(''),
  filePath = ref(''),
  newName = ref(''),
  originalText = ref(''),
  version = ref(''),
  uploadPicker = ref<HTMLInputElement>(),
  text = ref(''),
  image = ref(''),
  showHidden = ref(false),
  listError = ref('')
const { busy, perform } = useAction()
const { reload, error, loading } = useLoad(async () => {
  const [p, t, prefs] = await Promise.all([
    api(root + '?include_archived=true'),
    api('/api/chat/threads'),
    api('/api/chat/settings'),
  ])
  groups.value = p.folders || []
  pinned.value = prefs.settings?.pinnedChatIds || []
  projects.value = p.projects
  threads.value = t.threads
  if (selected.value && !current.value) selected.value = ''
  if (selected.value && page.value === 'files') await browse('')
})
watch(
  () => route.key,
  () => {
    if (route.page !== 'projects') return
    ticket++
    popup.value = ''
    listing.value = undefined
    selected.value = route.params.project || ''
    page.value = route.params.tab === 'git' ? 'git' : 'chat'
  }
)
function show(p?: Project) {
  navigate('projects', p ? { project: p.id } : {})
}
function manageMemory(scope = 'project') {
  perform(async () => {
    if (
      popup.value === 'memory' &&
      memoryText.value !== memoryOriginal.value &&
      !(await confirmAction('放弃尚未保存的记忆修改？'))
    )
      return
    const target = path.value
    const data = await api(target + '/memory?scope=' + scope)
    if (target !== path.value || !nativeOwner()) return
    memoryScope.value = scope
    memoryText.value = memoryOriginal.value = data.text
    memoryRevision.value = data.revision
    popup.value = 'memory'
  })
}
async function closeMemory() {
  if (memoryText.value !== memoryOriginal.value && !(await confirmAction('放弃尚未保存的记忆修改？'))) return
  popup.value = ''
  memoryText.value = memoryOriginal.value = memoryRevision.value = ''
}
async function saveMemory() {
  if (!memoryText.value.trim() && !(await confirmAction('清空当前范围内的本机记忆？'))) return
  await api(
    path.value + '/memory?scope=' + memoryScope.value,
    { text: memoryText.value.trim(), revision: memoryRevision.value },
    'PUT'
  )
  memoryOriginal.value = memoryText.value
  await closeMemory()
  notify('本机记忆已保存')
}
function edit(p?: Project, group = '') {
  groupId.value = group
  editing.value = p?.id || ''
  name.value = p?.name || ''
  prompt.value = p?.instructions || ''
  memory.value = p?.memoryMode || 'default'
  mcp.value = (p?.mcpServerIds || []).join('\n')
  disableMCP.value = !!p?.mcpServerIds && !p.mcpServerIds.length
  filePermission.value = !!p?.sandboxWorkingFolder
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
      sandboxWorkingFolder: filePermission.value,
      mcpServerIds: nativeOwner() && disableMCP.value ? [] : lines(mcp.value).length ? lines(mcp.value) : null,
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
      : await api(root, { ...settings, id: id(), createdAt: now, folderId: groupId.value })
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
  const result = await api(path.value + '?delete_files=' + deleting.value, undefined, 'DELETE')
  if (result?.cleanupError) notify(result.cleanupError, 'error')
  popup.value = ''
  show()
  await reload()
}
function attach() {
  perform(async () => {
    const local = localPicker.value
    const target = path.value
    const lease = nativeOwner()
      ? await desktop().PickWorkspaceFolder()
      : local
        ? await desktop().PickWorkspaceFolder()
        : ''
    if (target !== path.value) return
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
    if (token !== ticket) return
    listing.value = null
    listError.value = errorText(e)
  }
}
const fileLink = computed(() => path.value + '/files/content?path=' + esc(filePath.value))
function entryPath(f: any) {
  return f.path || [listing.value.path, f.name].filter(Boolean).join('/')
}
async function openEntry(f: any) {
  const full = entryPath(f)
  if (f.kind === 'dir') {
    await browse(full)
    return
  }
  const token = ++ticket
  filePath.value = full
  version.value = image.value = text.value = originalText.value = ''
  if (/\.(jpe?g|png|gif|bmp|webp|avif)$/i.test(full)) image.value = blobURL(fileLink.value)
  else if ((f.size || 0) <= 2e6) {
    const data = await (await blob(fileLink.value)).arrayBuffer()
    if (token !== ticket) return
    try {
      if (data.byteLength > 2e6) throw new Error()
      const decoded = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(data)
      if (decoded.includes('\0')) throw new Error()
      text.value = originalText.value = decoded
      if (writable.value) version.value = f.fingerprint || ''
    } catch {
      text.value = '二进制或非 UTF-8 文件，请下载后查看。'
    }
  } else text.value = '文件较大，请下载后查看。'
  popup.value = 'file'
}
async function closeFile() {
  if (version.value && originalText.value !== text.value && !(await confirmAction('放弃尚未保存的修改？'))) return
  popup.value = ''
}
function createEntry(kind: 'new-file' | 'new-dir') {
  newName.value = text.value = ''
  popup.value = kind
}
async function saveEntry() {
  const create = popup.value !== 'file'
  const name = newName.value.trim()
  if (create && (!name || name === '.' || name === '..' || /[/\\:]/.test(name)))
    throw new Error('请输入单个文件名或文件夹名。')
  const target = create ? [listing.value.path, name].filter(Boolean).join('/') : filePath.value
  const folder = popup.value === 'new-dir'
  if (folder) {
    await api(path.value + '/files', { path: target, kind: 'dir' })
  } else {
    const content =
      !create && originalText.value.includes('\r\n') ? text.value.replace(/\r?\n/g, '\r\n') : text.value
    if (new TextEncoder().encode(content).length > 2e6) throw new Error('文本大小不得超过 2,000,000 字节。')
    await api(
      path.value + '/files/content',
      { path: target, text: content, create, fingerprint: create ? '' : version.value },
      'PUT'
    )
  }
  popup.value = ''
  if (create && name.startsWith('.')) showHidden.value = true
  await browse(listing.value?.path || '', !!fileSearch.value)
  notify(folder ? '文件夹已创建' : '文件已保存')
}
function uploadFile() {
  const file = uploadPicker.value?.files?.[0]
  if (!file || !uploadPicker.value) return
  uploadPicker.value.value = ''
  const dir = listing.value.path
  perform(async () => {
    if (file.size > 512 * 1024 * 1024) throw new Error('单个文件不能超过 512 MiB。')
    const data = new FormData()
    data.append('file', file)
    await api(path.value + '/files/upload?path=' + esc(dir), data)
    if (file.name.startsWith('.')) showHidden.value = true
    await browse(dir)
    notify('文件已上传')
  })
}
async function removeEntry(f: any) {
  const file = entryPath(f)
  const target = path.value
  const location = current.value?.workingFolder ? '关联目录' : '项目工作区'
  if (
    !(await confirmAction(
      '将从' + location + '永久删除「' + file + '」。此操作无法撤销。',
      f.kind === 'dir' ? '删除空文件夹？' : '删除文件？'
    ))
  )
    return
  if (target !== path.value) return
  await api(target + '/files?path=' + esc(file) + '&fingerprint=' + esc(f.fingerprint), undefined, 'DELETE')
  await browse(listing.value?.path || '', !!fileSearch.value)
}
function chooseTab(key: string) {
  page.value = key
  if (key === 'files') browse('')
}
</script>
<template>
  <div class="page space">
    <div v-if="error" class="failure">{{ error }}</div>
    <ProjectIndex
      v-if="!current"
      :projects="projects"
      :folders="groups"
      :threads="threads"
      :loading="loading"
      @reload="reload"
      @create="(id) => edit(undefined, id)"
    />
    <template v-else>
      <div class="page-head">
        <div class="row fill">
          <button class="icon" title="所有项目" @click="show()"><ArrowLeft :size="18" /></button>
          <h1 class="truncate">{{ current.name }}</h1>
          <span v-if="current.archived" class="badge">已归档</span>
        </div>
        <div class="row">
          <button v-if="writable && current.memoryMode !== 'off'" :disabled="busy" @click="manageMemory()">
            <Brain :size="15" />
            本机记忆
          </button>
          <button class="icon" @click="edit(current)" title="编辑项目"><Pencil :size="16" /></button>
          <button
            class="icon"
            :disabled="busy"
            @click="perform(() => archive(current!))"
            :title="current.archived ? '恢复项目' : '归档项目'"
          >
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
        <div class="tools"><ProjectExport :project="current.id" /></div>
        <div v-if="current.instructions" class="callout instructions">{{ current.instructions }}</div>
        <div class="list panel spaced" v-if="activeThreads.length">
          <div v-for="t in activeThreads" :key="t.id" class="between">
            <button class="row fill subject" @click="navigate('chat', { thread: t.id })">
              <MessageSquare :size="16" />
              <span class="truncate">{{ t.unread ? '● ' : '' }}{{ t.title }}</span>
            </button>
            <span class="hint">{{ date(t.updatedAt || t.createdAt) }}</span>
            <button
              class="icon"
              :title="isPinned(t) ? '取消置顶' : '置顶对话'"
              :disabled="busy"
              @click="pinThread(t)"
            >
              <Pin :size="14" :fill="isPinned(t) ? 'currentColor' : 'none'" />
            </button>
            <button :disabled="busy" @click="threadAction(t, 'read')">
              {{ t.unread ? '标为已读' : '标为未读' }}
            </button>
            <ProjectExport :thread="t.id" />
            <button title="移出项目，保留对话" :disabled="busy" @click="threadAction(t, 'unfile')">
              移出项目
            </button>
            <button :disabled="busy" class="icon" title="归档对话" @click="threadAction(t, 'archive')">
              <Archive :size="14" />
            </button>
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
            <h3>{{ current.workingFolder ? '关联工作目录' : current.worktree ? 'Git 工作树' : '项目工作区' }}</h3>
            <p class="hint">{{ listing?.root || current.workingFolderDisplay || current.rootPath }}</p>
            <p class="failure" v-if="nativeOwner() && current.workingFolderStatus === 'unavailable'">
              目录不可用，请重新选择或取消关联。
            </p>
          </div>
          <button class="secondary" v-if="current.workingFolder" :disabled="busy" @click="perform(detach)">
            <Link2Off :size="14" />
            取消关联
          </button>
          <button
            v-if="!nativeOwner() || (writable && !current.worktree)"
            class="secondary"
            :disabled="busy"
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
        <div v-if="nativeOwner() && listing" class="tools">
          <span class="hint truncate fill" :title="listing.path">
            {{ fileSearch ? '项目内搜索' : '/' + listing.path }}
          </span>
          <template v-if="writable && !fileSearch">
            <button :disabled="busy" @click="createEntry('new-dir')">
              <FolderPlus :size="15" />
              新建文件夹
            </button>
            <button :disabled="busy" @click="createEntry('new-file')">
              <FilePlus2 :size="15" />
              新建文本
            </button>
            <input hidden ref="uploadPicker" type="file" @change="uploadFile" />
            <button class="secondary" :disabled="busy" @click="uploadPicker?.click()">
              <Upload :size="15" />
              上传文件
            </button>
          </template>
        </div>
        <p class="hint" v-if="writable && current.workingFolder">这里的文件操作会直接修改关联目录。</p>
        <p v-if="listError" class="failure">{{ listError }}</p>
        <div v-else-if="listing?.entries?.length" class="panel list">
          <div class="between" v-for="f in listing.entries" :key="f.path || f.name">
            <button class="subject fill" :disabled="busy" @click="perform(() => openEntry(f))">
              <Folder :size="16" v-if="f.kind === 'dir'" />
              <FileText :size="16" v-else />
              <span class="truncate">{{ f.path || f.name }}</span>
            </button>
            <span class="hint">{{ bytes(f.size) }}</span>
            <button
              v-if="writable && f.fingerprint"
              class="icon danger"
              :disabled="busy"
              @click="perform(() => removeEntry(f))"
              :title="f.kind === 'dir' ? '删除空文件夹' : '删除文件'"
            >
              <Trash2 :size="14" />
            </button>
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
            <option value="default">{{ nativeOwner() ? '允许选择个人和项目记忆' : '使用默认设置' }}</option>
            <option value="project_only">仅当前项目</option>
            <option value="off">关闭</option>
          </select>
        </label>
        <p v-if="nativeOwner()" class="hint">
          保存项目后可在「本机记忆」编辑内容。对话中通过「＋ → 本轮项目资料」选择，关闭记忆会保留已有文本。
        </p>
        <details>
          <summary>项目工具</summary>
          <div class="stack">
            <label>
              MCP 服务器 ID
              <textarea
                v-model="mcp"
                rows="2"
                :disabled="nativeOwner() && disableMCP"
                placeholder="每行一个，留空使用默认值"
              ></textarea>
            </label>
            <template v-if="nativeOwner()">
              <p class="hint">仅限使用列表中且已在对话中启用的服务器。留空沿用对话选择。</p>
              <label class="check">
                <input v-model="disableMCP" type="checkbox" />
                此项目禁用 MCP
              </label>
            </template>
            <label v-if="nativeOwner()" class="check">
              <input v-model="filePermission" type="checkbox" />
              允许在对话中选择项目文件工具
            </label>
            <p v-if="filePermission" class="hint">
              每个对话还需选择只读或读写。审批会标明项目文件路径。更换关联目录后授权会重置。
            </p>
            <label class="check" v-if="editing && current?.workingFolder">
              <input type="checkbox" v-model="folderSkills" />
              允许使用工作目录中的技能
            </label>
            <p v-if="nativeOwner() && folderSkills" class="hint">
              可在对话中选择工作目录下的 SKILL.md 或 skills、.agents/skills
              等目录中的技能。确认后只读取所选文本，本轮不会执行命令。
            </p>
          </div>
        </details>
        <div class="end"><button class="primary" :disabled="!name.trim() || busy">保存</button></div>
      </form>
    </Sheet>
    <Sheet v-if="popup === 'memory' && nativeOwner()" title="本机记忆" :busy="busy" @close="closeMemory">
      <div class="stack">
        <div class="tabs-row">
          <button :class="{ active: memoryScope === 'project' }" :disabled="busy" @click="manageMemory('project')">
            项目记忆
          </button>
          <button
            v-if="current?.memoryMode === 'default'"
            :class="{ active: memoryScope === 'personal' }"
            :disabled="busy"
            @click="manageMemory('personal')"
          >
            个人记忆
          </button>
        </div>
        <p class="hint">
          {{
            memoryScope === 'personal'
              ? '所有允许个人记忆的本机项目都可选用此内容。'
              : '此内容仅可在当前项目中选用。'
          }}
          本机记忆由你手动维护，每次使用前需在项目对话的「＋ → 本轮项目资料」中确认。
        </p>
        <textarea
          v-model="memoryText"
          rows="10"
          :disabled="busy"
          aria-label="本机记忆内容"
          placeholder="例如，项目术语、格式约定或常用单位"
        ></textarea>
        <p class="hint">最多 8 KiB。请勿填写密钥等敏感内容。清空文本并保存即可删除。</p>
      </div>
      <template #footer>
        <button :disabled="busy" @click="closeMemory">取消</button>
        <button class="primary" :disabled="busy || memoryText === memoryOriginal" @click="perform(saveMemory)">
          保存
        </button>
      </template>
    </Sheet>
    <Sheet v-if="popup === 'attach'" title="关联工作目录" :busy="busy" @close="popup = ''">
      <div class="stack">
        <p v-if="nativeOwner()">
          关联后可在项目中浏览和修改这个文件夹。原工作区文件仍会保留。请只选择与此项目相关的目录。
        </p>
        <p v-else>项目中的工具可按其权限访问所选文件夹。请只选择与此项目相关的目录。</p>
        <label v-if="!localPicker">
          服务端路径
          <input v-model="workingServer" placeholder="输入服务器可访问的目录" />
        </label>
      </div>
      <template #footer><button class="primary" @click="attach" :disabled="busy">选择并关联</button></template>
    </Sheet>
    <Sheet v-if="popup === 'delete'" title="删除项目" :busy="busy" @close="popup = ''">
      <div class="stack">
        <p>项目中的对话及知识索引也会被删除。若希望保留这些记录，可以归档项目。</p>
        <p v-if="nativeOwner() && current?.workingFolder" class="hint">关联工作目录及其中的文件会保留。</p>
        <p v-if="nativeOwner() && current?.worktree" class="hint">
          Git 工作树会保留在磁盘中。要一并移除，请先到版本控制页移除工作树。
        </p>
        <label class="check" v-if="!nativeOwner() || current?.canDeleteFiles">
          <input type="checkbox" v-model="deleting" />
          同时删除项目工作区文件
        </label>
      </div>
      <template #footer>
        <button class="secondary" @click="popup = ''">取消</button>
        <button class="danger" :disabled="busy" @click="perform(remove)">删除项目</button>
      </template>
    </Sheet>
    <Sheet
      v-if="popup === 'new-file' || popup === 'new-dir'"
      :title="popup === 'new-file' ? '新建文本文件' : '新建文件夹'"
      :busy="busy"
      @close="popup = ''"
    >
      <form class="stack" @submit.prevent="perform(saveEntry)">
        <label>
          名称
          <input
            v-model="newName"
            autofocus
            required
            :placeholder="popup === 'new-file' ? '说明.md' : '文件夹名'"
          />
        </label>
        <textarea
          v-if="popup === 'new-file'"
          class="mono"
          rows="12"
          v-model="text"
          placeholder="UTF-8 文本"
          spellcheck="false"
        ></textarea>
        <div class="end"><button class="primary" :disabled="!newName.trim() || busy">创建</button></div>
      </form>
    </Sheet>
    <Sheet v-if="popup === 'file'" :title="filePath" :width="770" :busy="busy" @close="closeFile">
      <img class="file-image" :src="image" v-if="image" alt="文件预览" />
      <textarea
        v-else-if="writable && version"
        v-model="text"
        rows="18"
        class="mono"
        spellcheck="false"
        aria-label="编辑文本文件"
      ></textarea>
      <pre v-else class="code">{{ text }}</pre>
      <template #footer>
        <button class="secondary" @click="download(fileLink, filePath.split('/').pop()!)">
          <Download :size="15" />
          下载副本
        </button>
        <button
          v-if="writable && version"
          class="primary"
          :disabled="busy || text === originalText"
          @click="perform(saveEntry)"
        >
          保存修改
        </button>
      </template>
    </Sheet>
  </div>
</template>
<style scoped>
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
