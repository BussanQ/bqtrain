<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronRight, Folder, FolderPlus, MessageSquare, Pin, Plus, RefreshCw } from 'lucide-vue-next'
import { api, navigate, confirmAction } from '../api'
import { date, esc, useAction } from './common'
import type { Project, Thread } from '../chat/protocol'
import Sheet from './Sheet.vue'
import ProjectExport from './ProjectExport.vue'
type Group = { name: string; id: string; parentId: string | null; version: string }
const props = defineProps<{ projects: Project[]; folders: Group[]; threads: Thread[]; loading: boolean }>()
const emit = defineEmits<{ create: [string]; reload: [] }>()
const search = ref(''),
  folder = ref('*'),
  archive = ref(false),
  sort = ref('desc'),
  expanded = ref<string[]>([])
const editor = ref<Group>(),
  name = ref(''),
  parent = ref('')
const group = computed(() => props.folders.find((g) => g.id === folder.value))
const options = computed(() =>
  props.folders.map((g) => ({ ...g, title: fullName(g) })).sort((a, b) => a.title.localeCompare(b.title, 'zh-CN'))
)
const groups = computed(() => props.folders.filter((g) => !g.parentId || g.parentId === folder.value))
function chain(g?: Group) {
  const out: Group[] = []
  while (g && out.length < 32) {
    out.unshift(g)
    const key = g.parentId
    g = props.folders.find((p) => p.id === key)
  }
  return out
}
function fullName(g?: Group) {
  return chain(g)
    .map((x) => x.name)
    .join(' / ')
}
function inFolder(p: Project) {
  if (folder.value === '*') return true
  if (!folder.value) return !p.folderId
  return chain(props.folders.find((g) => g.id === p.folderId)).some((g) => g.id === folder.value)
}
const chats = computed(() => {
  const map = new Map<string, Thread[]>()
  for (const t of props.threads) {
    if (!t.projectId || t.modelType === 'model2' || t.archived) continue
    const rows = map.get(t.projectId) || []
    rows.push(t)
    map.set(t.projectId, rows)
  }
  return map
})
const shown = computed(() => {
  const q = search.value.trim().toLowerCase()
  return props.projects
    .filter(
      (p) =>
        p.archived === archive.value &&
        inFolder(p) &&
        (!q ||
          [p.name, p.instructions, p.workingFolderDisplay].some((v) => v?.toLowerCase().includes(q)) ||
          chats.value.get(p.id)?.some((t) => t.title.toLowerCase().includes(q)))
    )
    .sort(
      (a, b) =>
        Number(!!b.pinned) - Number(!!a.pinned) ||
        (sort.value === 'name'
          ? a.name.localeCompare(b.name, 'zh-CN')
          : ((b.lastActivityAt || b.updatedAt) - (a.lastActivityAt || a.updatedAt)) *
            (sort.value === 'desc' ? 1 : -1))
    )
})
const { busy, perform } = useAction()
watch(
  () => props.folders,
  () => {
    if (folder.value !== '*' && folder.value && !group.value) folder.value = '*'
  }
)
function edit(g?: Group) {
  editor.value = g || { id: '', name: '', parentId: group.value?.id || null, version: '' }
  parent.value = editor.value.parentId || ''
  name.value = editor.value.name
}
function save() {
  const current = editor.value
  if (!current || !name.value.trim()) return
  void perform(async () => {
    const data = await api(
      '/api/chat/project-folders',
      { id: current.id, version: current.version, name: name.value.trim(), parentId: parent.value },
      current.id ? 'PATCH' : 'POST'
    )
    folder.value = data.id
    editor.value = undefined
    emit('reload')
  })
}
function remove(g: Group) {
  void perform(async () => {
    if (!(await confirmAction('删除文件夹「' + g.name + '」？其中的项目与子文件夹会移到上级，文件和对话保留。')))
      return
    await api('/api/chat/project-folders', { id: g.id, version: g.version }, 'DELETE')
    folder.value = g.parentId || '*'
    emit('reload')
  })
}
function place(p: Project, values: { pinned?: boolean; folderId?: string }) {
  void perform(async () => {
    await api('/api/chat/projects/' + esc(p.id) + '/placement', values, 'PUT')
    emit('reload')
  })
}
function toggle(p: Project) {
  expanded.value = expanded.value.includes(p.id)
    ? expanded.value.filter((k) => k !== p.id)
    : [...expanded.value, p.id]
}
</script>
<template>
  <div class="page-head">
    <div>
      <h1>项目</h1>
      <p>在同一项目中共享指令、资料和工作目录。</p>
    </div>
    <div class="tools">
      <ProjectExport />
      <button class="secondary" @click="edit()">
        <FolderPlus :size="15" />
        {{ group ? '新建子文件夹' : '新建文件夹' }}
      </button>
      <button class="primary" @click="emit('create', group?.id || '')">
        <Plus :size="15" />
        新建项目
      </button>
    </div>
  </div>
  <div class="tabs-row">
    <button :class="{ active: !archive }" @click="archive = false">我的项目</button>
    <button :class="{ active: archive }" @click="archive = true">已归档</button>
  </div>
  <div class="tools">
    <input type="search" v-model="search" placeholder="查找项目或对话" />
    <select v-model="folder" aria-label="项目文件夹">
      <option value="*">所有文件夹</option>
      <option value="">未归类</option>
      <option v-for="g in options" :key="g.id" :value="g.id">{{ g.title }}</option>
    </select>
    <select v-model="sort" aria-label="项目排序">
      <option value="desc">最新活动优先</option>
      <option value="asc">最早活动优先</option>
      <option value="name">按名称</option>
    </select>
    <button class="icon" title="刷新" @click="emit('reload')">
      <RefreshCw :size="15" :class="{ spin: loading }" />
    </button>
  </div>
  <div v-if="folders.length" class="tools folders">
    <button @click="folder = '*'">全部</button>
    <template v-for="g in chain(group)" :key="g.id">
      <ChevronRight :size="12" />
      <button @click="folder = g.id">{{ g.name }}</button>
    </template>
    <template v-if="group">
      <button @click="edit(group)">重命名或移动</button>
      <button class="danger" @click="remove(group)">删除文件夹</button>
    </template>
    <div class="fill"></div>
    <button
      v-for="g in groups.filter((x) => (group ? x.parentId === group.id : !x.parentId))"
      :key="g.id"
      class="secondary"
      @click="folder = g.id"
    >
      <Folder :size="14" />
      {{ g.name }}
    </button>
  </div>
  <div class="grid3 spaced">
    <article v-for="p of shown" :key="p.id" class="panel card">
      <div class="between">
        <select
          class="placement"
          :aria-label="p.name + ' 所属文件夹'"
          :value="p.folderId || ''"
          @change="place(p, { folderId: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">未归类</option>
          <option v-for="g in options" :value="g.id" :key="g.id">{{ g.title }}</option>
        </select>
        <button
          class="icon"
          :aria-pressed="!!p.pinned"
          :title="p.pinned ? '取消置顶' : '置顶项目'"
          @click="place(p, { pinned: !p.pinned })"
        >
          <Pin :size="15" :fill="p.pinned ? 'currentColor' : 'none'" />
        </button>
      </div>
      <button class="tile" @click="navigate('projects', { project: p.id })">
        <b class="truncate">{{ p.name }}</b>
        <span class="truncate hint">{{ p.workingFolderDisplay || p.instructions || '独立工作区' }}</span>
        <small class="hint">{{ date(p.lastActivityAt || p.updatedAt) }}</small>
      </button>
      <div class="between">
        <button :aria-expanded="expanded.includes(p.id)" @click="toggle(p)">
          <MessageSquare :size="14" />
          {{ chats.get(p.id)?.length || 0 }} 个对话
          <span v-if="chats.get(p.id)?.some((t) => t.unread)" class="badge">未读</span>
        </button>
        <button
          class="icon"
          v-if="!p.archived"
          title="新建项目对话"
          @click="navigate('chat', { project: p.id, new: '1' })"
        >
          <Plus :size="16" />
        </button>
      </div>
      <template v-if="expanded.includes(p.id)">
        <button
          class="truncate"
          v-for="t in chats.get(p.id)"
          :key="t.id"
          @click="navigate('chat', { thread: t.id })"
        >
          {{ t.unread ? '● ' : '' }}{{ t.title }}
        </button>
      </template>
    </article>
  </div>
  <div class="empty" v-if="!shown.length">
    <Folder :size="30" />
    <b>{{ loading ? '读取中…' : search ? '没有匹配的项目' : archive ? '没有已归档项目' : '此处暂无项目' }}</b>
  </div>
  <Sheet
    v-if="editor"
    :title="editor.id ? '编辑项目文件夹' : '新建项目文件夹'"
    :busy="busy"
    @close="editor = undefined"
  >
    <form id="project-folder" class="stack" @submit.prevent="save">
      <label>
        文件夹名称
        <input autofocus required maxlength="128" v-model.trim="name" />
      </label>
      <label>
        上级文件夹
        <select v-model="parent">
          <option value="">顶层</option>
          <option
            v-for="g in options.filter((g) => !chain(g).some((x) => x.id === editor?.id))"
            :key="g.id"
            :value="g.id"
          >
            {{ g.title }}
          </option>
        </select>
      </label>
    </form>
    <template #footer>
      <button @click="editor = undefined">取消</button>
      <button form="project-folder" class="primary" :disabled="busy || !name.trim()">保存</button>
    </template>
  </Sheet>
</template>
<style scoped>
.card,
.tile {
  display: grid;
  min-width: 0;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  text-align: left;
  align-content: start;
}
.tile {
  justify-content: stretch;
  justify-items: start;
  padding: 5px;
  height: auto;
}
.tile b {
  font-size: 16px;
}
.tile .truncate {
  width: 100%;
}
.folders {
  margin-top: 12px;
}
.placement {
  font-size: 12px;
  border: none;
  padding-left: 4px;
  min-width: 0;
  width: auto;
  max-width: 82%;
  color: var(--muted);
}
.empty {
  display: grid;
  place-items: center;
  padding: 50px;
  gap: 12px;
  color: var(--muted);
}
</style>
