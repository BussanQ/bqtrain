<script setup lang="ts">
import { label as translateUI } from '../words'
import { formattedDate } from '../formatting.ts'
import { computed, onDeactivated, ref, watch } from 'vue'
import {
  ArrowDown,
  ArrowDownToLine,
  ArrowUp,
  ArrowUpRight,
  BookOpen,
  Copy,
  Eye,
  FilePlus2,
  FileText,
  ListOrdered,
  MessageSquarePlus,
  PencilLine,
  Plus,
  RefreshCw,
  Save,
  Search,
  Trash2,
  Upload,
  X,
} from 'lucide-vue-next'
import { alertError, api, confirmAction, copy, navigate, notify, route, saveText } from '../api'
import { newID } from './protocol'
import type { PromptEntry } from './people'
import { promptText, readPrompts, writePrompts, type Format, type PromptList, type SavedPrompt } from './prompts'
import Dialog from './Dialog.vue'
import Markdown from './Markdown.vue'

const tabs = ['entries', 'lists'] as const
type Tab = (typeof tabs)[number]
const tab = ref<Tab>('entries')
const data = ref<{ entries: PromptEntry[]; lists: PromptList[] }>({ entries: [], lists: [] })
const query = ref('')
const loading = ref(false)
const busy = ref(false)
const issue = ref('')
const file = ref<HTMLInputElement>()
const editing = ref<SavedPrompt>()
const baseline = ref('')
const preview = ref(false)
const choose = ref('')
const exportOpen = ref(false)
const format = ref<Format>('jsonl')
const all = ref(false)
const limit = ref(100)
const importState = ref<ReturnType<typeof readPrompts>>()
const rows = computed(() => data.value[tab.value])
const label = computed(() => (tab.value === 'entries' ? '提示词' : '提示词列表'))
const exists = computed(() => rows.value.some((x) => x.id === editing.value?.id))
const valid = computed(() => !!editing.value && !!promptText(editing.value).trim() && !!editing.value.name.trim())
const changed = computed(() => JSON.stringify(editing.value) !== baseline.value && !!editing.value)
const filtered = computed(() =>
  rows.value
    .filter((x) => [x.name, promptText(x)].join('\n').toLowerCase().includes(query.value.trim().toLowerCase()))
    .sort((a, b) => b.updatedAt - a.updatedAt)
)
let seq = 0
function kindLabel(t: Tab) {
  return t === 'entries' ? '单条提示词' : '提示词列表'
}
function date(time: number) {
  return formattedDate(time, { month: 'short', day: 'numeric' })
}
function reset(target?: SavedPrompt) {
  const now = Date.now()
  const item = target
    ? JSON.parse(JSON.stringify(target))
    : {
        id: newID(),
        name: '',
        createdAt: now,
        updatedAt: now,
        ...(tab.value === 'entries' ? { text: '' } : { items: ['', ''] }),
      }
  editing.value = item
  baseline.value = JSON.stringify(item)
  preview.value = false
  choose.value = ''
  limit.value = 100
}
async function safeToLeave() {
  return (
    !busy.value &&
    (!changed.value || (await confirmAction('当前修改尚未保存，继续后会放弃这次修改。', '放弃修改？')))
  )
}
async function open(item?: SavedPrompt) {
  if (item && item.id === editing.value?.id) return
  if (await safeToLeave()) reset(item)
}
async function changeTab(target: Tab) {
  if (target === tab.value || !(await safeToLeave())) return
  tab.value = target
  query.value = ''
  reset(filtered.value[0])
}
async function refresh(preferred = '') {
  const ticket = ++seq
  loading.value = true
  issue.value = ''
  try {
    const [e, l] = await Promise.all([
      api<{ entries: PromptEntry[] }>('/api/prompts/entries'),
      api<{ lists: PromptList[] }>('/api/prompts/lists'),
    ])
    if (ticket !== seq) return
    data.value = { entries: e.entries, lists: l.lists }
    if (changed.value && !preferred) return
    reset(rows.value.find((x) => x.id === (preferred || editing.value?.id)) || filtered.value[0])
  } catch (e) {
    issue.value = e instanceof Error ? e.message : String(e)
  } finally {
    if (ticket === seq) loading.value = false
  }
}
watch(
  () => route.key,
  async () => {
    if (route.page !== 'prompts') return
    if (route.params.tab === 'lists' && !changed.value) tab.value = 'lists'
    await refresh()
    if (route.params.text && !changed.value) {
      tab.value = 'entries'
      reset()
      if (editing.value && 'text' in editing.value) {
        editing.value.text = route.params.text
        editing.value.name = route.params.name || ''
      }
    }
  },
  { immediate: true }
)
onDeactivated(() => {
  exportOpen.value = false
  importState.value = undefined
})
function normalized(row: SavedPrompt) {
  const base = { ...row, name: row.name.trim(), updatedAt: Date.now() }
  return 'items' in row ? { ...base, items: row.items.filter((v) => v.trim()) } : base
}
async function save(duplicate = false) {
  const source = editing.value
  if (!source || busy.value || !valid.value) return
  const item = normalized(source)
  if (duplicate) {
    item.id = newID()
    item.createdAt = item.updatedAt
    item.name = item.name.slice(0, 495) + ' 副本'
  }
  busy.value = true
  try {
    await api('/api/prompts/' + tab.value + '/' + encodeURIComponent(item.id), item, 'PUT')
    reset(item)
    query.value = ''
    await refresh(item.id)
    notify(duplicate ? '已另存为副本' : '已保存' + label.value)
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
async function remove() {
  const item = editing.value
  if (
    !item ||
    busy.value ||
    !exists.value ||
    !(await confirmAction('删除「' + item.name + '」及其内容？', '删除' + label.value + '？'))
  )
    return
  busy.value = true
  try {
    await api('/api/prompts/' + tab.value + '/' + encodeURIComponent(item.id), undefined, 'DELETE')
    editing.value = undefined
    await refresh()
  } catch (e) {
    alertError(e)
  } finally {
    busy.value = false
  }
}
function move(index: number, by: number) {
  const item = editing.value
  if (item && 'items' in item) item.items.splice(index + by, 0, ...item.items.splice(index, 1))
}
function append(text = '') {
  const item = editing.value
  if (!item || !('items' in item)) return
  const slot = item.items.findIndex((s) => !s.trim())
  if (text && slot >= 0) item.items[slot] = text
  else item.items.push(text)
  limit.value = Math.max(limit.value, item.items.length)
  choose.value = ''
}
function send(text: string) {
  navigate('chat', { new: '1', prompt: text })
}
async function importFile(event: Event) {
  const el = event.target as HTMLInputElement
  const src = el.files?.[0]
  el.value = ''
  if (!src || !(await safeToLeave())) return
  try {
    importState.value = readPrompts(await src.text(), src.name, newID)
  } catch (e) {
    alertError(e)
  }
}
async function applyImport() {
  const batch = importState.value
  if (!batch || busy.value) return
  busy.value = true
  const selected = batch.entries.length ? 'entries' : 'lists'
  const id = batch[selected][0]?.id
  try {
    for (const t of tabs)
      if (batch[t].length) {
        await api('/api/prompts/' + t + '/bulk', { [t]: batch[t] })
        batch[t] = []
      }
    tab.value = selected
    query.value = ''
    importState.value = undefined
    await refresh(id)
    notify('导入完成')
  } catch (e) {
    alertError(e)
    await refresh()
  } finally {
    busy.value = false
  }
}
function openExport() {
  all.value = !valid.value
  exportOpen.value = true
}
async function saveFile() {
  const items: SavedPrompt[] = all.value ? rows.value : editing.value ? [normalized(editing.value)] : []
  if (!items.length) return
  const base = (all.value ? label.value : items[0].name).replace(/[\\/:*?"<>|]/g, '-').slice(0, 100)
  try {
    await saveText(
      base + (format.value === 'training' ? '-training.jsonl' : '.' + format.value),
      writePrompts(items, format.value)
    )
    exportOpen.value = false
  } catch (e) {
    alertError(e)
  }
}
</script>
<template>
  <div class="page prompts">
    <div class="page-head">
      <h1>提示词库</h1>
      <div class="row tools">
        <button class="secondary" :disabled="busy" @click="file?.click()">
          <Upload :size="15" />
          导入
        </button>
        <input ref="file" type="file" hidden accept=".json,.jsonl,.ndjson,.csv,.md,.txt" @change="importFile" />
        <button class="secondary" :disabled="!valid && !rows.length" @click="openExport">
          <ArrowDownToLine :size="15" />
          导出
        </button>
        <button class="primary" :disabled="busy" @click="open()">
          <Plus :size="16" />
          {{ translateUI('新建' + label) }}
        </button>
      </div>
    </div>
    <div class="bar">
      <button
        v-for="t in tabs"
        :key="t"
        :aria-pressed="t === tab"
        :class="{ active: t === tab }"
        @click="changeTab(t)"
      >
        <component :is="t === 'entries' ? FileText : ListOrdered" :size="15" />
        {{ translateUI(kindLabel(t)) }}
        <span>{{ data[t].length }}</span>
      </button>
      <button class="icon" title="刷新" :disabled="loading" @click="refresh()"><RefreshCw :size="15" /></button>
    </div>
    <p v-if="issue" class="issue">{{ issue }}</p>
    <section class="workspace panel">
      <aside>
        <label class="filter">
          <Search :size="15" />
          <input v-model="query" type="search" placeholder="搜索名称或内容" />
        </label>
        <div class="list">
          <button
            v-for="item in filtered"
            :key="item.id"
            :class="{ chosen: editing?.id === item.id }"
            @click="open(item)"
          >
            <div class="row">
              <b class="truncate">{{ item.name }}</b>
              <span v-if="'items' in item" class="badge">{{ item.items.length }} 条</span>
              <small v-else>{{ date(item.updatedAt) }}</small>
            </div>
            <span class="truncate">{{ promptText(item) }}</span>
          </button>
          <div v-if="!filtered.length" class="empty">
            <BookOpen :size="23" :stroke-width="1.5" />
            <b>{{ loading ? '正在读取…' : query ? '没有匹配项' : translateUI('暂无' + label) }}</b>
            <p v-if="!query && !loading">保存后可在对话中快速插入。</p>
          </div>
        </div>
      </aside>
      <div v-if="editing" class="editor">
        <header class="between">
          <div class="row">
            <h3>{{ translateUI((exists ? '编辑' : '新建') + label) }}</h3>
            <span v-if="changed" class="unsaved">未保存</span>
          </div>
          <div class="row">
            <button
              class="icon"
              :title="preview ? '返回编辑' : 'Markdown 预览'"
              :aria-pressed="preview"
              @click="preview = !preview"
            >
              <component :is="preview ? PencilLine : Eye" :size="16" />
            </button>
            <button
              class="icon"
              title="复制内容"
              :disabled="!promptText(editing).trim()"
              @click="copy(promptText(editing))"
            >
              <Copy :size="15" />
            </button>
            <button v-if="exists" class="icon" title="另存为副本" :disabled="busy || !valid" @click="save(true)">
              <FilePlus2 :size="15" />
            </button>
            <button v-if="exists" class="icon danger" title="删除" :disabled="busy" @click="remove">
              <Trash2 :size="15" />
            </button>
          </div>
        </header>
        <div class="fields" @keydown.meta.s.prevent="save()" @keydown.ctrl.s.prevent="save()">
          <input
            v-model="editing.name"
            class="name"
            maxlength="500"
            :placeholder="translateUI(label + '名称')"
            :disabled="busy || preview"
            aria-label="名称"
          />
          <div v-if="preview" class="preview">
            <Markdown :text="promptText(editing) || '尚未填写内容'" />
          </div>
          <textarea
            v-else-if="'text' in editing"
            v-model="editing.text"
            aria-label="提示词内容"
            :disabled="busy"
            rows="13"
            maxlength="100000"
            placeholder="输入可重复使用的提示词，支持 Markdown 预览。"
          ></textarea>
          <div v-else class="items">
            <div v-for="(line, index) in editing.items.slice(0, limit)" :key="index" class="item">
              <div class="between">
                <b>第 {{ index + 1 }} 条</b>
                <div class="row">
                  <button class="icon" title="在聊天中使用" :disabled="!line.trim()" @click="send(line)">
                    <ArrowUpRight :size="14" />
                  </button>
                  <button class="icon" title="上移" :disabled="!index" @click="move(index, -1)">
                    <ArrowUp :size="14" />
                  </button>
                  <button
                    class="icon"
                    title="下移"
                    :disabled="index === editing.items.length - 1"
                    @click="move(index, 1)"
                  >
                    <ArrowDown :size="14" />
                  </button>
                  <button
                    class="icon"
                    title="移除"
                    :disabled="editing.items.length === 1"
                    @click="editing.items.splice(index, 1)"
                  >
                    <X :size="14" />
                  </button>
                </div>
              </div>
              <textarea
                v-model="editing.items[index]"
                :aria-label="'第 ' + (index + 1) + ' 条提示词'"
                rows="3"
                :disabled="busy"
                placeholder="输入一条提示词"
              ></textarea>
            </div>
            <button v-if="editing.items.length > limit" class="secondary" @click="limit += 100">显示更多</button>
            <div v-if="editing.items.length < 10000" class="row">
              <button class="secondary" @click="append()">
                <Plus :size="14" />
                添加一条
              </button>
              <select
                v-if="data.entries.length"
                v-model="choose"
                aria-label="从提示词库添加"
                @change="append(choose)"
              >
                <option value="" disabled>从单条提示词添加</option>
                <option v-for="entry in data.entries" :key="entry.id" :value="entry.text">{{ entry.name }}</option>
              </select>
            </div>
          </div>
        </div>
        <footer class="between">
          <span class="muted">
            {{ 'items' in editing ? editing.items.filter((x) => x.trim()).length + ' 条 · ' : ''
            }}{{ promptText(editing).length.toLocaleString() }} 字符
          </span>
          <div class="row">
            <button class="secondary" :disabled="!promptText(editing).trim()" @click="send(promptText(editing))">
              <MessageSquarePlus :size="15" />
              在对话中使用
            </button>
            <button class="primary" :disabled="busy || !valid || !changed" @click="save()">
              <Save :size="15" />
              保存
            </button>
          </div>
        </footer>
      </div>
    </section>
    <Dialog v-if="exportOpen" :title="translateUI('导出' + label)" @close="exportOpen = false">
      <div class="stack options">
        <label>
          范围
          <select v-model="all">
            <option :value="false" :disabled="!valid">当前{{ translateUI(label) }}（包含未保存的修改）</option>
            <option :value="true" :disabled="!rows.length">
              全部已保存的{{ translateUI(label) }}（{{ rows.length }}）
            </option>
          </select>
        </label>
        <label>
          格式
          <select v-model="format">
            <option value="jsonl">JSONL</option>
            <option value="json">JSON</option>
            <option value="csv">CSV</option>
            <option value="training">ShareGPT 训练模板</option>
            <option value="txt">纯文本</option>
          </select>
        </label>
        <p v-if="format === 'training'" class="muted">
          每条提示词作为用户消息导出，助手回复留空，请在训练前补充。
        </p>
        <p v-if="format === 'csv'" class="muted">以公式符号开头的单元格会添加英文单引号，避免电子表格自动计算。</p>
      </div>
      <template #footer>
        <button @click="exportOpen = false">取消</button>
        <button class="primary" @click="saveFile">
          <ArrowDownToLine :size="15" />
          导出
        </button>
      </template>
    </Dialog>
    <Dialog v-if="importState" title="导入提示词" @close="importState = undefined">
      <div class="stack">
        <p>
          将新增 {{ importState.entries.length }} 条提示词和
          {{ importState.lists.length }} 个列表，已有内容会保留。
        </p>
        <p v-if="importState.skipped" class="muted">跳过 {{ importState.skipped }} 条无法识别的记录。</p>
      </div>
      <template #footer>
        <button @click="importState = undefined">取消</button>
        <button class="primary" :disabled="busy" @click="applyImport">
          <Upload :size="15" />
          导入
        </button>
      </template>
    </Dialog>
  </div>
</template>
<style scoped>
.prompts {
  max-width: 1410px;
  height: 100%;
  display: flex;
  flex-direction: column;
  min-height: 590px;
}
.bar {
  display: flex;
  gap: 12px;
  margin-bottom: 18px;
  border-bottom: 1px solid var(--border);
}
.bar button {
  border-radius: 8px 8px 0 0;
  padding: 10px 12px 13px;
  font-weight: 500;
  position: relative;
  color: var(--muted);
}
.bar .active {
  color: var(--accent);
}
.bar .active:after {
  content: '';
  position: absolute;
  height: 2px;
  background: currentColor;
  left: 3px;
  right: 3px;
  bottom: -1px;
}
.bar button span {
  font-size: 12px;
  background: var(--soft);
  min-width: 20px;
  border-radius: 9px;
  padding: 2px 5px;
}
.bar .icon {
  margin-left: auto;
  padding: 6px;
}
.workspace {
  display: grid;
  flex: 1;
  grid-template-columns: minmax(215px, 28%) minmax(0, 1fr);
  min-height: 0;
  padding: 0;
  overflow: hidden;
}
aside,
.editor {
  display: flex;
  min-height: 0;
  flex-direction: column;
  min-width: 0;
}
aside {
  border-right: 1px solid var(--border);
}
.filter {
  margin: 16px;
  position: relative;
}
.filter svg {
  position: absolute;
  top: 10px;
  left: 11px;
  color: var(--muted);
}
.filter input {
  padding-left: 32px;
}
.list {
  padding: 0 10px 12px;
  flex: 1;
  min-height: 0;
  overflow: auto;
}
.list button {
  display: grid;
  width: 100%;
  margin: 3px 0;
  text-align: left;
  align-items: center;
  justify-content: stretch;
  padding: 12px;
  color: var(--text);
  border-radius: 9px;
}
.list .chosen {
  background: var(--tint);
  color: var(--accent);
}
.list button .row {
  min-width: 0;
  justify-content: space-between;
}
.list b {
  font-weight: 550;
}
.list button > span,
.list small {
  font-size: 12px;
  color: var(--muted);
}
.list small {
  white-space: nowrap;
}
.empty {
  display: grid;
  gap: 10px;
  text-align: center;
  justify-items: center;
  padding: 50px 10px;
  font-size: 13px;
  color: var(--muted);
}
.empty b {
  color: var(--text);
}
.issue {
  margin-bottom: 10px;
  color: var(--danger);
}
.editor header,
.editor footer {
  padding: 14px 20px;
  flex-wrap: wrap;
  gap: 6px;
}
.editor header .row {
  gap: 4px;
}
.editor footer {
  border-top: 1px solid var(--border);
  font-size: 13px;
}
.editor footer > span {
  font-size: 12px;
}
.unsaved {
  font-size: 12px;
  color: var(--warning);
  margin-left: 5px;
}
.fields {
  display: flex;
  min-height: 0;
  flex: 1;
  flex-direction: column;
  gap: 14px;
  padding: 0 20px 18px;
  overflow: auto;
}
.fields .name {
  font-weight: 550;
  font-size: 15px;
  flex: none;
  color: var(--text);
  opacity: 1;
}
.fields > textarea,
.preview {
  flex: 1;
  min-height: 170px;
  resize: none;
  overflow: auto;
  line-height: 1.8;
  font-size: 14px;
  padding: 13px;
}
.preview {
  background: var(--bg);
  border-radius: 8px;
}
.items {
  display: grid;
  gap: 15px;
}
.item .row {
  gap: 1px;
}
.item b {
  color: var(--muted);
  font-size: 12px;
  font-weight: 500;
}
.item .between {
  margin-bottom: 5px;
}
.item textarea {
  line-height: 1.65;
}
.options label {
  display: grid;
  gap: 7px;
}
@container (max-width:760px) {
  .workspace {
    grid-template-columns: 190px minmax(0, 1fr);
  }
  .editor header,
  .editor footer {
    padding: 12px;
  }
  .fields {
    padding: 0 12px 12px;
  }
  .tools button {
    font-size: 13px;
    padding: 7px 9px;
  }
  .filter {
    margin: 12px;
  }
}
@container (max-width:580px) {
  .workspace {
    grid-template-columns: 1fr;
    grid-template-rows: 160px minmax(0, 1fr);
  }
  .page-head {
    flex-wrap: wrap;
  }
  aside {
    border-right: 0;
    border-bottom: 1px solid var(--border);
  }
  .prompts {
    min-height: 790px;
  }
}
</style>
