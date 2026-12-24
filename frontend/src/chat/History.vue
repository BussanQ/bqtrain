<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import {
  Archive,
  ArchiveRestore,
  ArrowRightLeft,
  Check,
  Ellipsis,
  Folder,
  GitFork,
  MessageSquareText,
  Moon,
  Pencil,
  Pin,
  Search,
  SquarePen,
  Trash2,
  X,
} from 'lucide-vue-next'
import { api, confirmAction, navigate, notify } from '../api'
import { textOf, type Thread, type Message } from './protocol'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const term = ref('')
const filter = ref('')
const mode = ref<'active' | 'archived' | 'sleep'>('active')
const selected = ref<Thread>()
const title = ref('')
const project = ref('')
const work = ref(false)
const snippets = ref(new Map<string, string>())
const searching = ref(false)
let timer: ReturnType<typeof setTimeout>
let serial = 0

function key(t: Thread) {
  return t.pairId || t.id
}
function group(t: Thread) {
  return t.pairId ? chat.threads.filter((a) => a.pairId === t.pairId) : [t]
}
function isPinned(t: Thread) {
  return chat.pinned.includes(key(t))
}
const candidates = computed(() =>
  chat.threads.filter((t) => {
    if (filter.value && filter.value !== (t.projectId || 'unfiled')) return false
    const sleeping = !!(t.sleepUntil && t.sleepUntil > Date.now())
    return mode.value === 'archived' ? t.archived : !t.archived && (mode.value === 'sleep' ? sleeping : !sleeping)
  })
)
const rows = computed(() => {
  const query = term.value.toLocaleLowerCase().trim()
  const seen = new Set<string>()
  return candidates.value
    .filter((t) => {
      if (
        seen.has(key(t)) ||
        (query && ![t.title, t.modelId].join(' ').toLocaleLowerCase().includes(query) && !snippets.value.has(t.id))
      )
        return false
      seen.add(key(t))
      return true
    })
    .sort((a, b) => Number(isPinned(b)) - Number(isPinned(a)))
})

watch([term, mode, filter], () => {
  const ticket = ++serial
  clearTimeout(timer)
  snippets.value = new Map()
  selected.value = undefined
  const query = term.value.trim().toLocaleLowerCase()
  searching.value = !!query
  if (!query) return
  timer = setTimeout(async () => {
    const ids = candidates.value.map((t) => t.id)
    try {
      for (let i = 0; i < ids.length && serial === ticket; i += 25) {
        const result = await api<{ messagesByThreadId: Record<string, Message[]> }>('/api/chat/messages:batch', {
          threadIds: ids.slice(i, i + 25),
          view: 'search',
        })
        if (serial !== ticket) return
        for (const [id, list] of Object.entries(result.messagesByThreadId)) {
          for (const m of list) {
            const text = textOf(m).replace(/\s+/g, ' ')
            const index = text.toLocaleLowerCase().indexOf(query)
            if (index === -1) continue
            snippets.value.set(id, (index > 20 ? '…' : '') + text.slice(Math.max(0, index - 20), index + 65))
            break
          }
        }
      }
    } catch (e) {
      if (serial === ticket) chat.report(e)
    } finally {
      if (serial === ticket) searching.value = false
    }
  }, 320)
})
onUnmounted(() => {
  clearTimeout(timer)
  serial++
})

function select(t: Thread) {
  if (selected.value?.id === t.id) {
    selected.value = undefined
    return
  }
  selected.value = t
  title.value = t.title
  project.value = t.projectId || ''
}
function date(t: Thread) {
  const d = new Date((mode.value === 'sleep' && t.sleepUntil) || t.updatedAt || t.createdAt)
  return d.toDateString() === new Date().toDateString()
    ? d.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit' })
    : d.toLocaleDateString('zh-CN', { month: 'short', day: 'numeric' })
}
async function update(t: Thread, patch: Partial<Thread>) {
  if (work.value) return
  work.value = true
  try {
    await Promise.all(group(t).map((thread) => chat.patchThread(thread.id, patch)))
    if (key(t) === (chat.primary.thread && key(chat.primary.thread)) && 'projectId' in patch)
      chat.projectId = patch.projectId || ''
    selected.value = undefined
  } catch (e) {
    chat.report(e)
  } finally {
    work.value = false
  }
}
async function remove(t: Thread) {
  if (
    !(await confirmAction('将删除“' + t.title + '”的消息及关联的对话文档，并保留工具写入的文件。', '删除对话？'))
  )
    return
  work.value = true
  try {
    const ids = group(t).map((thread) => thread.id)
    await api('/api/chat/threads', { ids }, 'DELETE')
    if (chat.primary.thread && ids.includes(chat.primary.thread.id)) chat.fresh('', false)
    selected.value = undefined
    await chat.refreshHistory()
    notify('对话已删除')
  } catch (e) {
    chat.report(e)
  } finally {
    work.value = false
  }
}
function create() {
  chat.fresh(filter.value === 'unfiled' ? '' : filter.value, false)
}
</script>
<template>
  <Dialog title="历史对话" :width="486" drawer @close="chat.close">
    <div class="row search">
      <Search :size="15" />
      <input v-model="term" type="search" autofocus placeholder="搜索标题、模型和消息正文" />
      <button class="primary" :disabled="!chat.idle" @click="create">
        <SquarePen :size="15" />
        新对话
      </button>
    </div>
    <div class="tabs row">
      <button :class="{ current: mode === 'active' }" @click="mode = 'active'">最近</button>
      <button :class="{ current: mode === 'sleep' }" @click="mode = 'sleep'">稍后</button>
      <button :class="{ current: mode === 'archived' }" @click="mode = 'archived'">归档</button>
      <select v-model="filter" aria-label="项目">
        <option value="">所有项目</option>
        <option value="unfiled">未分组</option>
        <option v-for="p in chat.projects" :key="p.id" :value="p.id">{{ p.name }}</option>
      </select>
    </div>
    <div class="summary row">
      {{ rows.length }} 条对话
      <span v-if="searching">· 正在检索正文…</span>
    </div>
    <div v-for="t in rows" :key="t.id" class="entry" :class="{ open: selected?.id === t.id }">
      <div class="row item">
        <button class="conversation" :disabled="!chat.idle" :title="t.title" @click="chat.openThread(t.id)">
          <component
            :is="
              isPinned(t) ? Pin : t.pairId ? ArrowRightLeft : t.forkedFromThreadId ? GitFork : MessageSquareText
            "
            :size="16"
          />
          <div>
            <b class="truncate">{{ t.title }}</b>
            <small class="truncate">
              {{
                snippets.get(t.id) ||
                chat.projects.find((p) => p.id === t.projectId)?.name ||
                chat.models.find(t.modelId)?.name ||
                '对话'
              }}
            </small>
          </div>
          <time>{{ date(t) }}</time>
        </button>
        <button class="icon" title="编辑对话" aria-label="编辑对话" @click="select(t)">
          <component :is="selected?.id === t.id ? X : Ellipsis" :size="17" />
        </button>
      </div>
      <div v-if="selected?.id === t.id" class="details">
        <form @submit.prevent="update(t, { title: title.trim(), projectId: project || null })">
          <input v-model="title" aria-label="对话标题" required />
          <div class="row">
            <select v-model="project" aria-label="移动到项目">
              <option value="">未分组</option>
              <option v-for="p in chat.projects" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
            <button class="secondary" :disabled="!title.trim() || work || chat.busy">
              <Check :size="14" />
              保存
            </button>
          </div>
        </form>
        <div class="actions row">
          <button :disabled="work" @click="chat.pin(key(t))">
            <Pin :size="14" />
            {{ isPinned(t) ? '取消置顶' : '置顶' }}
          </button>
          <button :disabled="work || chat.busy" @click="update(t, { archived: !t.archived })">
            <Archive :size="14" />
            {{ t.archived ? '取消归档' : '归档' }}
          </button>
          <button
            v-if="!t.archived"
            :disabled="work || chat.busy"
            @click="update(t, { sleepUntil: mode === 'sleep' ? null : Date.now() + 86400000 })"
          >
            <Moon :size="14" />
            {{ mode === 'sleep' ? '唤醒' : '稍后一天' }}
          </button>
          <button class="danger" :disabled="work || chat.busy" @click="remove(t)">
            <Trash2 :size="14" />
            删除
          </button>
        </div>
      </div>
    </div>
    <p v-if="!rows.length && !searching" class="empty">
      {{
        term
          ? '没有找到相关对话'
          : mode === 'active'
            ? '还没有对话，发送第一条消息后会在这里显示。'
            : '当前分类没有对话。'
      }}
    </p>
    <template #footer>
      <button class="backup" :disabled="chat.busy" @click="chat.show('import')">
        <ArchiveRestore :size="15" />
        备份与导入
      </button>
      <button
        @click="
          () => {
            chat.close()
            navigate('projects')
          }
        "
      >
        <Folder :size="15" />
        管理项目
      </button>
      <button class="secondary" :disabled="chat.busy" @click="chat.editProject()">
        <Pencil :size="15" />
        创建项目
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.backup {
  margin-right: auto;
}
.search {
  position: relative;
  margin-bottom: 14px;
}
.search > svg {
  position: absolute;
  left: 11px;
  color: var(--muted);
}
.search input {
  padding-left: 34px;
}
.tabs {
  gap: 3px;
}
.tabs button,
.details button,
.summary {
  font-size: 12px;
}
.tabs button.current {
  background: var(--tint);
  color: var(--accent);
}
.tabs select {
  width: 43%;
  margin-left: auto;
  font-size: 13px;
}
.summary {
  color: var(--muted);
  margin: 19px 0 8px;
}
.entry {
  border-radius: 10px;
  margin-bottom: 4px;
}
.entry:hover,
.entry.open {
  background: var(--soft);
}
.item {
  gap: 0;
  padding-right: 4px;
}
.conversation {
  flex: 1;
  min-width: 0;
  text-align: left;
  padding: 12px 10px;
  gap: 11px;
}
.conversation > div {
  flex: 1;
  min-width: 0;
  display: grid;
  gap: 2px;
}
.conversation b {
  font-weight: 500;
}
.conversation svg,
.conversation small,
time,
.item .icon {
  color: var(--muted);
}
time {
  font-size: 11px;
}
.details {
  padding: 4px 10px 12px;
  font-size: 13px;
}
.details form {
  display: grid;
  gap: 9px;
}
.actions {
  margin-top: 10px;
  gap: 0;
  flex-wrap: wrap;
}
.actions .danger {
  margin-left: auto;
}
.empty {
  color: var(--muted);
  padding: 52px 8px;
  font-size: 13px;
  text-align: center;
}
</style>
