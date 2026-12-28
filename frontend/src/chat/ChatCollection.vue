<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { fileActions } from './resourceMenu'
import { Ellipsis, Bookmark, Download, ExternalLink, History, Paperclip, Search, Undo2 } from 'lucide-vue-next'
import { alertError, api, blob, blobURL, download, notify } from '../api'
import { restricted, user } from '../web'
import { openPicture } from './pictures'
import ChatDirectory from './ChatDirectory.vue'
import { bytes, date } from '../workspace/common'
import Dialog from './Dialog.vue'
import { threadPath } from './generation'
import { textOf } from './protocol'
import type { Chat } from './useChat'
const { chat, embedded, initial } = defineProps<{
  chat: Chat
  embedded?: boolean
  initial?: 'files' | 'edits' | 'dir'
}>()
const emit = defineEmits<{ jump: [id: string, index: number] }>()
type Saved = { threadId: string; id: string; title: string; text: string; bookmark: number }
type Item = {
  id: string
  source: string
  messageId?: string
  fileName: string
  name?: string
  contentType: string
  edited?: boolean
  sizeBytes: number
  updatedAt: number
}
type Plan = {
  changes: { path: string; reason?: string; to: string; from: string }[]
  count: number
  fingerprint: string
}
const thread = chat.primary.thread?.id || ''
const tab = ref<'files' | 'bookmarks' | 'rewind' | 'dir' | 'edits'>(
  initial || (chat.rewindFrom ? 'rewind' : thread && !restricted.value ? 'files' : 'bookmarks')
)
const files = ref<Item[]>([]),
  marks = ref<Saved[]>([]),
  query = ref(''),
  only = ref(false),
  sort = ref('recent'),
  type = ref('')
const preview = ref<Item>(),
  content = ref(''),
  working = ref(false)
const mode = ref('both'),
  through = ref(chat.rewindFrom),
  plan = ref<Plan>()
const messages = computed(() => chat.turns[0])
const matches = (text: string) => text.toLowerCase().includes(query.value.toLowerCase().trim())
const selected = computed(() =>
  files.value
    .filter(
      (v) =>
        matches(v.name || v.fileName) &&
        (!only.value || v.edited) &&
        (!type.value || v.contentType?.startsWith(type.value))
    )
    .sort((a, b) =>
      sort.value === 'name'
        ? a.fileName.localeCompare(b.fileName)
        : sort.value === 'size'
          ? b.sizeBytes - a.sizeBytes
          : b.updatedAt - a.updatedAt
    )
)
const saved = computed(() => marks.value.filter((v) => matches(v.title + ' ' + v.text)))
const url = (v: Item) =>
  v.source === 'sandbox' && user.value?.owner !== false
    ? threadPath(thread) + '/workdir/content?path=' + encodeURIComponent(v.name || v.fileName)
    : '/api/library/items/download?id=' + encodeURIComponent(v.id)
const params = () => ({ mode: mode.value, tip: messages.value.at(-1)?.id, through: through.value })
let seq = 0
watch(
  [tab, mode, through],
  async () => {
    const turn = ++seq
    preview.value = undefined
    plan.value = undefined
    try {
      working.value = true
      if (tab.value === 'files' && thread) files.value = (await api(threadPath(thread) + '/files')).files
      else if (tab.value === 'bookmarks') marks.value = (await api('/api/chat/bookmarks')).items
      else if (tab.value === 'rewind' && through.value) {
        const result = await api(threadPath(thread) + '/rewind', { action: 'preview', ...params() })
        if (turn === seq) plan.value = result
      }
    } catch (e) {
      if (turn === seq) alertError(e)
    } finally {
      if (turn === seq) working.value = false
    }
  },
  { immediate: true }
)
async function jump(id: string, t = thread) {
  if (!chat.idle) return
  if (t !== thread) await chat.openThread(t)
  const i = chat.lanes.findIndex((l) => l.thread?.id === t),
    lane = chat.lanes[i]
  const message = lane?.messages.find((m) => m.id === id)
  if (!message) {
    notify('该消息不可用。', 'info')
    return
  }
  if (!chat.turns[i].some((m) => m.id === id)) await chat.switchBranch(lane, message)
  await nextTick()
  emit('jump', id, i)
}
function actions(e: MouseEvent, item: Item) {
  const locator =
    item.source === 'sandbox' && user.value?.owner !== false
      ? { thread, path: item.name || item.fileName }
      : undefined
  fileActions(e, {
    name: item.fileName,
    url: url(item),
    size: item.sizeBytes,
    contentType: item.contentType,
    locator,
    preview: () => void view(item),
  })
}
async function view(item: Item) {
  if (preview.value?.id === item.id) {
    preview.value = undefined
    return
  }
  preview.value = item
  content.value = ''
  if (item.sizeBytes > 1 << 20 || /^(image|audio|video)\//.test(item.contentType)) return
  try {
    const text = await (await blob(url(item))).text()
    if (item.id === preview.value?.id) content.value = text.includes('\0') ? '' : text
  } catch (e) {
    alertError(e)
  }
}
async function remove(v: Saved) {
  try {
    await api(threadPath(v.threadId) + '/bookmark', { id: v.id, enabled: false })
    marks.value = marks.value.filter((row) => row.id !== v.id)
    const m = chat.primary.messages.find((m) => m.id === v.id)
    if (m?.metadata) delete m.metadata.bookmark
  } catch (e) {
    alertError(e)
  }
}
async function apply() {
  if (!plan.value || working.value || !chat.idle) return
  working.value = true
  chat.contextBusy = true
  try {
    const result = await api(threadPath(thread) + '/rewind', {
      action: 'apply',
      ...params(),
      fingerprint: plan.value.fingerprint,
    })
    chat.primary.tip = result.tip
    chat.primary.undoRewind = result.fingerprint
    await chat.promptQueue.pause()
    chat.close()
    notify('已恢复 ' + result.restored + ' 个文件，跳过 ' + result.skipped.length + ' 个。')
  } catch (e) {
    alertError(e)
  } finally {
    working.value = false
    chat.contextBusy = false
  }
}
</script>
<template>
  <Dialog
    :embedded="embedded"
    title="对话资料"
    drawer
    :width="tab === 'edits' ? 900 : tab === 'dir' ? 660 : 520"
    @close="chat.close"
  >
    <div class="collection">
      <nav v-if="!embedded">
        <button v-if="thread && !restricted" :class="{ selected: tab === 'files' }" @click="tab = 'files'">
          <Paperclip :size="15" />
          文件
        </button>
        <template v-if="thread && !restricted && user?.owner !== false">
          <button :class="{ selected: tab === 'dir' }" @click="tab = 'dir'">工作目录</button>
          <button :class="{ selected: tab === 'edits' }" @click="tab = 'edits'">变更</button>
        </template>
        <button :class="{ selected: tab === 'bookmarks' }" @click="tab = 'bookmarks'">
          <Bookmark :size="15" />
          全部书签
        </button>
        <button v-if="thread && !restricted" :class="{ selected: tab === 'rewind' }" @click="tab = 'rewind'">
          <History :size="15" />
          回退
        </button>
      </nav>
      <ChatDirectory
        v-if="tab === 'dir' || tab === 'edits'"
        :key="tab"
        :thread="thread"
        :edits="tab === 'edits'"
        :idle="chat.idle"
        @jump="(id) => jump(id)"
      />
      <template v-else-if="tab === 'rewind'">
        <label>
          回退到的消息
          <select v-model="through">
            <option value="">选择消息</option>
            <option v-for="(m, index) in messages" :value="m.id" :key="m.id">
              {{ index + 1 }} · {{ m.role === 'user' ? '我' : '助手' }} ·
              {{ textOf(m).slice(0, 46) || '附件或工具' }}
            </option>
          </select>
        </label>
        <label>
          范围
          <select v-model="mode">
            <option value="both">对话和文件</option>
            <option value="conversation">仅回退对话</option>
            <option value="files">仅恢复文件</option>
          </select>
        </label>
        <p>
          保留选中的消息，后续消息仍保存在原分支。文件仅涉及当前对话工作目录中由工具修改的内容，不更改关联项目、软件包或系统文件。
        </p>
        <template v-if="plan">
          <strong v-if="mode !== 'files'">将回退 {{ plan.count }} 条消息</strong>
          <div v-if="mode !== 'conversation'">
            <p>
              将恢复 {{ plan.changes.filter((c) => !c.reason).length }} 个文件。单个文件超过 4 MiB
              或内容有冲突时将跳过。
            </p>
            <div class="item" v-for="file in plan.changes" :key="file.path">
              <span>{{ file.path }}</span>
              <small>{{ file.reason ? '跳过 · ' + file.reason : file.to ? '恢复旧内容' : '移除新文件' }}</small>
            </div>
          </div>
          <button class="primary" :disabled="!chat.idle || working" @click="apply">
            <Undo2 :size="15" />
            确认回退
          </button>
        </template>
      </template>
      <template v-else>
        <label class="search">
          <Search :size="15" />
          <input v-model="query" :placeholder="tab === 'files' ? '搜索对话文件' : '搜索消息和标题'" />
        </label>
        <template v-if="tab === 'files'">
          <div class="toolbar">
            <select aria-label="文件类型" v-model="type">
              <option value="">全部类型</option>
              <option value="text">文本</option>
              <option value="image">图片</option>
              <option value="video">视频</option>
              <option value="audio">音频</option>
              <option value="application">文档</option>
            </select>
            <select v-model="sort" aria-label="排序方式">
              <option value="recent">最近更新</option>
              <option value="name">文件名</option>
              <option value="size">按大小</option>
            </select>
            <label>
              <input type="checkbox" v-model="only" />
              仅编辑过
            </label>
          </div>
          <p v-if="!working && !selected.length">当前对话没有符合条件的附件或工具文件。</p>
          <div class="item" v-for="item in selected" :key="item.id">
            <button class="fill" @click="view(item)" @contextmenu="actions($event, item)">
              {{ item.name || item.fileName }}
              <small>
                {{ bytes(item.sizeBytes) }} ·
                {{ item.edited ? '已编辑' : item.source === 'sandbox' ? '工作目录' : '附件' }}
              </small>
            </button>
            <button v-if="item.messageId" class="icon" title="在对话中显示" @click="jump(item.messageId)">
              <ExternalLink :size="15" />
            </button>
            <button class="icon" title="文件操作" aria-haspopup="menu" @click="actions($event, item)">
              <Ellipsis :size="15" />
            </button>
            <button class="icon" title="下载" @click="download(url(item), item.fileName)">
              <Download :size="15" />
            </button>
            <div v-if="preview?.id === item.id" class="preview">
              <img
                v-if="item.contentType?.startsWith('image/')"
                :src="blobURL(url(item))"
                :alt="item.fileName"
                :data-path="url(item)"
                data-picture
                tabindex="0"
                role="button"
                @click="openPicture($event)"
                @keydown.enter="openPicture($event)"
                @keydown.space="openPicture($event)"
              />
              <audio v-else-if="item.contentType?.startsWith('audio/')" controls :src="blobURL(url(item))" />
              <video v-else-if="item.contentType?.startsWith('video/')" controls :src="blobURL(url(item))" />
              <pre v-else-if="content">{{ content }}</pre>
              <small v-else>请下载查看原文件。</small>
            </div>
          </div>
        </template>
        <template v-else>
          <p v-if="!working && !saved.length">在消息操作栏中点击书签，即可在这里快速返回。</p>
          <div v-for="v in saved" class="item" :key="v.id">
            <button class="fill" :disabled="chat.busy" @click="jump(v.id, v.threadId)">
              <small>{{ v.title }} · {{ date(v.bookmark) }}</small>
              {{ v.text?.slice(0, 200) || '附件或工具' }}
            </button>
            <button class="icon" title="取消书签" @click="remove(v)">
              <Bookmark :size="16" fill="currentColor" />
            </button>
          </div>
        </template>
      </template>
      <p v-if="working">正在读取…</p>
    </div>
  </Dialog>
</template>
<style scoped>
.collection {
  display: flex;
  flex-direction: column;
  gap: 14px;
  font-size: 13px;
}
nav,
.toolbar,
.item,
.search,
button {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}
nav {
  border-bottom: 1px solid var(--border);
}
nav button,
.fill {
  background: none;
  border: 0;
  padding: 8px 9px;
  color: inherit;
}
nav button.selected {
  color: var(--accent);
  box-shadow: inset 0 -2px var(--accent);
}
.fill {
  flex: 1;
  min-width: 0;
  white-space: normal;
  overflow-wrap: anywhere;
  text-align: left;
  display: block;
}
.item {
  border-bottom: 1px solid var(--border);
  padding: 4px 0;
  overflow-wrap: anywhere;
}
small {
  display: block;
  color: var(--muted);
  font-size: 12px;
}
.search input {
  flex: 1;
}
select {
  max-width: 100%;
  margin-left: 4px;
}
p {
  line-height: 1.6;
  color: var(--muted);
  margin: 0;
}
.preview {
  flex-basis: 100%;
  max-width: 100%;
  max-height: 40vh;
  overflow: auto;
}
.preview > * {
  max-width: 100%;
}
pre {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}
</style>
