<script setup lang="ts">
import { dayOnly, clockOnly, formattedDate } from '../formatting.ts'
import { computed, onMounted, onUnmounted, ref, watch } from 'vue'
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
import { api, navigate, route } from '../api'
import { textOf, type Thread, type Message } from './protocol'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
import { shortcutFor, editable } from '../shortcuts'
import { batchChat, bulkCommand } from './chatCommands'
const batch = ref(chat.panel === 'selectChats')
const checked = ref(new Set<string>())
const term = ref('')
const filter = ref('')
const mode = ref<'active' | 'archived' | 'sleep'>(route.params.archived === '1' ? 'archived' : 'active')
const selected = ref<Thread>()
const title = ref('')
const project = ref('')
const batchTarget = ref<string>()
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
  checked.value.clear()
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
  return dayOnly(d) === dayOnly(new Date()) ? clockOnly(d) : formattedDate(d, { month: 'short', day: 'numeric' })
}
async function update(t: Thread, patch: Partial<Thread>) {
  if (work.value) return
  work.value = true
  try {
    if ('projectId' in patch) {
      if (t.projectId === patch.projectId && patch.title) await batchChat(chat, 'rename', [t], patch.title)
      else if (!(await chat.moveThreads(patch.projectId || '', [t], patch.title))) return
    } else await Promise.all(group(t).map((thread) => chat.patchThread(thread.id, patch)))
    selected.value = undefined
  } catch (e) {
    chat.report(e)
  } finally {
    work.value = false
  }
}
async function remove(t: Thread) {
  if (work.value || !chat.idle) return
  work.value = true
  try {
    if (await batchChat(chat, 'delete', [t])) selected.value = undefined
  } catch (e) {
    chat.report(e)
  } finally {
    work.value = false
  }
}
const chosen = computed(() => rows.value.filter((row) => checked.value.has(key(row))))
function all() {
  batch.value = true
  selected.value = undefined
  checked.value = new Set(rows.value.map(key))
}
function clear() {
  batchTarget.value = undefined
  batch.value = false
  checked.value.clear()
}
function check(t: Thread) {
  if (!batch.value) {
    void chat.openThread(t.id)
    return
  }
  const id = key(t)
  if (checked.value.has(id)) checked.value.delete(id)
  else checked.value.add(id)
}
async function change(action: string) {
  if (work.value || !chat.idle) return
  work.value = true
  try {
    if (action === 'move') {
      if (
        batchTarget.value !== undefined &&
        chosen.value.length &&
        (await chat.moveThreads(batchTarget.value, chosen.value))
      )
        clear()
    } else if (await batchChat(chat, action, chosen.value, '', true)) clear()
  } catch (e) {
    chat.report(e)
  } finally {
    work.value = false
  }
}
function shortcut(e: KeyboardEvent) {
  if (
    !['history', 'selectChats'].includes(chat.panel) ||
    e.defaultPrevented ||
    e.isComposing ||
    e.keyCode === 229 ||
    e.repeat
  )
    return
  const id = shortcutFor(e)
  if ((batch.value && e.key === 'Escape') || id === 'clearChatSelection') {
    clear()
  } else if (editable(e) && id === 'selectAllChats' && !e.shiftKey && !e.altKey && e.key.toLowerCase() === 'a')
    return
  else if (id === 'selectAllChats') all()
  else {
    const action = bulkCommand(chat, id, chosen.value)
    if (!action) return
    void change(action)
  }
  e.preventDefault()
  e.stopImmediatePropagation()
}
onMounted(() => {
  if (batch.value) all()
  window.addEventListener('keydown', shortcut, true)
})
onUnmounted(() => window.removeEventListener('keydown', shortcut, true))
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
      <button
        v-if="!batch"
        @click="
          () => {
            batch = true
            selected = undefined
          }
        "
      >
        多选
      </button>
      <template v-else>
        <button @click="all">全选</button>
        <button @click="clear">退出多选</button>
      </template>
      <span v-if="searching">· 正在检索正文…</span>
    </div>
    <div class="row batch" v-if="batch">
      <span>选中 {{ chosen.length }} 条</span>
      <button :disabled="work || !chosen.length" @click="change(mode === 'archived' ? 'restore' : 'archive')">
        {{ mode === 'archived' ? '恢复' : '归档' }}
      </button>
      <button :disabled="work || !chosen.length" @click="change(chosen.every(isPinned) ? 'unpin' : 'pin')">
        {{ chosen.length && chosen.every(isPinned) ? '取消置顶' : '置顶' }}
      </button>
      <button :disabled="work || !chosen.length" @click="change('unread')">标为未读</button>
      <button :disabled="work || !chosen.length" @click="change('read')">已读</button>
      <button class="danger" :disabled="work || !chosen.length" @click="change('delete')">删除</button>
      <div class="row bulk-move">
        <select v-model="batchTarget" aria-label="批量移动到项目" :disabled="work">
          <option :value="undefined" disabled>移动到项目…</option>
          <option value="">移出项目</option>
          <option v-for="p in chat.projects.filter((p) => !p.archived)" :key="p.id" :value="p.id">
            {{ p.name }}
          </option>
        </select>
        <button
          :disabled="work || !chosen.length || batchTarget === undefined || !chat.idle"
          @click="change('move')"
        >
          移动所选
        </button>
      </div>
    </div>
    <div v-for="t in rows" :key="t.id" class="entry" :class="{ open: selected?.id === t.id }">
      <div class="row item">
        <input
          type="checkbox"
          v-if="batch"
          :aria-label="'选择 ' + t.title"
          :checked="checked.has(key(t))"
          @change="check(t)"
        />
        <button class="conversation" :disabled="!chat.idle" :title="t.title" @click="check(t)">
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
          <span v-if="t.unread || t.pending" class="badge">{{ t.pending ? '进行中' : '未读' }}</span>
          <time>{{ date(t) }}</time>
        </button>
        <button v-if="!batch" class="icon" title="编辑对话" aria-label="编辑对话" @click="select(t)">
          <component :is="selected?.id === t.id ? X : Ellipsis" :size="17" />
        </button>
      </div>
      <div v-if="selected?.id === t.id" class="details">
        <form @submit.prevent="update(t, { title: title.trim(), projectId: project || null })">
          <input v-model="title" aria-label="对话标题" required />
          <div class="row">
            <select v-model="project" aria-label="移动到项目">
              <option value="">未分组</option>
              <option v-for="p in chat.projects.filter((p) => !p.archived)" :key="p.id" :value="p.id">
                {{ p.name }}
              </option>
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
.bulk-move {
  flex: 1 0 100%;
  min-width: 0;
}
.bulk-move select {
  flex: 1;
  min-width: 0;
}
.batch {
  font-size: 12px;
  flex-wrap: wrap;
  padding: 8px;
  border-radius: 8px;
  background: var(--tint);
  gap: 4px;
}
.batch button,
.summary button {
  font-size: 12px;
  padding: 5px 8px;
}
.batch span {
  color: var(--accent);
}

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
