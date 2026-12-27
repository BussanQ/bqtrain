<script setup lang="ts">
import { computed, ref } from 'vue'
import { ArrowDownToLine, ArrowLeft, FileJson, LoaderCircle, Upload } from 'lucide-vue-next'
import { api, confirmAction, download, notify } from '../api'
import { readHistory, withoutSystemMessages, type ImportBatch } from './history'
import { newID, type Thread } from './protocol'
import { threadPath } from './generation'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const file = ref<HTMLInputElement>()
const batch = ref<ImportBatch>()
const progress = ref('')
const working = ref(false)
const problem = ref('')
const ids = ref<string[]>([])
const query = ref('')
const project = ref('')
const original = ref(true)
const keepModels = ref(false)
const keepPrompts = ref(true)
const keepArchive = ref(true)
const archiveOnly = ref(false)
const selected = computed(() => new Set(ids.value))
const visible = computed(
  () =>
    batch.value?.conversations.filter((row) =>
      row.thread.title.toLowerCase().includes(query.value.trim().toLowerCase())
    ) || []
)
const committed = ref<string[]>([])
const done = ref(false)
const all = computed(() => visible.value.length > 0 && visible.value.every((r) => selected.value.has(r.thread.id)))
function select() {
  const rows = new Set(visible.value.map((r) => r.thread.id))
  if (all.value) ids.value = ids.value.filter((id) => !rows.has(id))
  else ids.value = Array.from(new Set([...ids.value, ...rows]))
}
function close() {
  if (!working.value) chat.show('history')
}
async function read(input?: File) {
  if (!input || working.value) return
  working.value = true
  problem.value = ''
  batch.value = undefined
  progress.value = '读取备份文件'
  done.value = false
  try {
    const contents = await input.text()
    batch.value = readHistory(contents, input.name)
    ids.value = batch.value.conversations.map((c) => c.thread.id)
    original.value = !!batch.value.projects.length
    query.value = ''
    project.value = ''
  } catch (e) {
    problem.value = e instanceof Error ? e.message : String(e)
  } finally {
    working.value = false
    progress.value = ''
  }
}
function choose(e: Event) {
  const input = e.target as HTMLInputElement
  void read(input.files?.[0])
  input.value = ''
}
async function exportAll() {
  if (working.value) return
  working.value = true
  problem.value = ''
  progress.value = '生成备份'
  try {
    await download(
      '/api/chat/export?archived=' + archiveOnly.value,
      'BQTrain-' + (archiveOnly.value ? '归档' : '对话') + '-' + new Date().toISOString().slice(0, 10) + '.json'
    )
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
    progress.value = ''
  }
}
async function run() {
  const contents = batch.value
  if (!contents || working.value || !chat.idle) return
  const rows = contents.conversations.filter((r) => selected.value.has(r.thread.id))
  if (!rows.length) return
  if (!(await confirmAction('将新建 ' + rows.length + ' 条对话，已有记录会保留。', '导入所选对话？'))) return
  working.value = true
  committed.value = []
  problem.value = ''
  const projects = new Map<string, string>()
  const pairs = new Map<string, string>()
  try {
    if (original.value) {
      for (const item of contents.projects) {
        if (!rows.some((r) => r.projectID === item.id)) continue
        progress.value = '创建项目 ' + item.name
        const id = newID()
        await api('/api/chat/projects', {
          ...item,
          id,
          createdAt: Date.now(),
          updatedAt: Date.now(),
          instructions: keepPrompts.value ? item.instructions : '',
        })
        projects.set(item.id, id)
      }
    }
    const totals = new Map<string, number>()
    for (const row of rows) if (row.pairID) totals.set(row.pairID, (totals.get(row.pairID) || 0) + 1)
    for (const [index, row] of rows.entries()) {
      progress.value = '导入对话 ' + (index + 1) + ' / ' + rows.length
      const pairId = row.pairID && totals.get(row.pairID) === 2 ? pairs.get(row.pairID) || newID() : undefined
      if (pairId && row.pairID) pairs.set(row.pairID, pairId)
      const thread: Thread = {
        ...row.thread,
        pairId,
        modelType: pairId ? row.thread.modelType : row.thread.modelType === 'lora' ? 'lora' : 'base',
        modelId: keepModels.value ? row.thread.modelId : '',
        modelGgufVariant: keepModels.value ? row.thread.modelGgufVariant : null,
        settings: {
          ...row.thread.settings,
          systemPrompt: keepPrompts.value ? row.thread.settings?.systemPrompt : '',
        },
        projectId: original.value ? projects.get(row.projectID || '') || null : project.value || null,
        archived: keepArchive.value && row.thread.archived,
      }
      await api('/api/chat/threads', thread)
      committed.value.push(thread.id)
      const messages = keepPrompts.value ? row.messages : withoutSystemMessages(row.messages)
      for (let start = 0; start < messages.length; start += 100) {
        await api(
          threadPath(thread.id) + '/messages?echoMessages=false',
          { messages: messages.slice(start, start + 100) },
          'PUT'
        )
      }
    }
    done.value = true
    notify('已导入 ' + rows.length + ' 条对话')
  } catch (e) {
    // The server has per-thread writes. Only undo fresh rows acknowledged by this import.
    const warnings: string[] = []
    if (committed.value.length) {
      try {
        await api('/api/chat/threads', { ids: committed.value }, 'DELETE')
      } catch {
        warnings.push('部分新建对话可能仍保留。')
      }
    }
    for (const id of projects.values()) {
      try {
        await api('/api/chat/projects/' + encodeURIComponent(id), undefined, 'DELETE')
      } catch {
        warnings.push('新建项目未能移除。')
      }
    }
    problem.value = [e instanceof Error ? e.message : String(e), ...warnings, '请重新选择文件后再试。'].join(' ')
    batch.value = undefined
  } finally {
    await chat.refreshHistory().catch(chat.report)
    working.value = false
    progress.value = ''
  }
}
</script>
<template>
  <Dialog title="备份与导入" :width="600" @close="close">
    <div class="stack io">
      <p v-if="problem" role="alert" class="error">{{ problem }}</p>
      <div v-if="done" class="stack finished">
        <h3>导入完成</h3>
        <p>已新建 {{ committed.length }} 条对话，可通过历史记录搜索。</p>
        <button v-if="committed.length" class="secondary" @click="chat.openThread(committed[0])">
          打开第一条对话
        </button>
      </div>
      <template v-else-if="!batch">
        <h3>导出历史记录</h3>
        <p>备份包含项目、消息、提示词、附件内容及工具记录。请妥善保存。</p>
        <div class="between">
          <label class="row">
            <input v-model="archiveOnly" type="checkbox" />
            仅导出已归档对话
          </label>
          <button class="secondary" :disabled="working" @click="exportAll">
            <ArrowDownToLine :size="15" />
            导出 JSON
          </button>
        </div>
        <hr />
        <h3>从文件导入</h3>
        <button
          class="drop"
          :disabled="working"
          @click="file?.click()"
          @dragover.prevent
          @drop.prevent="read($event.dataTransfer?.files[0])"
        >
          <FileJson :size="24" />
          <b>选择或拖入 JSON / JSONL</b>
          <span>BQTrain 备份、ChatGPT、Claude、ShareGPT、OpenAI 消息</span>
        </button>
        <input ref="file" hidden type="file" accept=".json,.jsonl,.ndjson" @change="choose" />
      </template>
      <template v-else>
        <div class="between">
          <h3>{{ batch.format }} · {{ batch.conversations.length }} 条对话</h3>
          <button :disabled="working" @click="batch = undefined">重新选择</button>
        </div>
        <p v-if="batch.ignored">跳过 {{ batch.ignored }} 条空白或无法识别的记录。</p>
        <div class="row">
          <input v-model="query" type="search" placeholder="搜索标题" />
          <button class="secondary" :disabled="working || !visible.length" @click="select">
            {{ all ? '取消全选' : '选择全部' }}
          </button>
        </div>
        <div class="rows">
          <label v-for="r in visible" :key="r.thread.id" class="row">
            <input v-model="ids" type="checkbox" :value="r.thread.id" :disabled="working" />
            <b class="truncate">{{ r.thread.title }}</b>
            <span v-if="r.thread.archived" class="badge">已归档</span>
            <small>{{ r.messages.length }} 条消息</small>
          </label>
        </div>
        <fieldset :disabled="working">
          <label v-if="batch.projects.length" class="row">
            <input v-model="original" type="checkbox" />
            按原分组新建项目
          </label>
          <label v-if="!original" class="row">
            目标项目
            <select v-model="project">
              <option value="">未分组</option>
              <option v-for="p in chat.projects" :key="p.id" :value="p.id">{{ p.name }}</option>
            </select>
          </label>
          <label class="row">
            <input v-model="keepArchive" type="checkbox" />
            保留归档状态
          </label>
          <label class="row">
            <input v-model="keepPrompts" type="checkbox" />
            保留会话与项目指令
          </label>
          <label class="row">
            <input v-model="keepModels" type="checkbox" />
            恢复模型和连接标识
          </label>
        </fieldset>
        <p>仅导入数据。工具授权、工作目录、运行任务和关联索引不会随备份恢复。</p>
      </template>
      <span v-if="working" class="row">
        <LoaderCircle :size="15" />
        {{ progress }}
      </span>
    </div>
    <template #footer>
      <button :disabled="working" @click="close">
        <ArrowLeft :size="14" />
        历史对话
      </button>
      <button v-if="batch && !done" class="primary" :disabled="working || !ids.length || !chat.idle" @click="run">
        <Upload :size="15" />
        导入 {{ ids.length }} 条
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.io {
  font-size: 13px;
  min-width: 0;
}
.io p {
  color: var(--muted);
  line-height: 1.65;
  overflow-wrap: anywhere;
}
.io .error {
  color: var(--danger);
}
hr {
  width: 100%;
  border: 0;
  border-top: 1px solid var(--border);
  margin: 3px auto;
}
.drop {
  display: grid;
  justify-items: center;
  gap: 10px;
  color: var(--accent);
  border: 1px dashed var(--border);
  padding: 30px 16px;
  white-space: normal;
}
.drop span {
  font-size: 12px;
  color: var(--muted);
}
.rows {
  max-height: 26vh;
  overflow: auto;
  min-width: 0;
}
.rows label {
  padding: 9px 7px;
  cursor: pointer;
  border-radius: 8px;
}
.rows label:hover {
  background: var(--hover);
}
.rows b {
  font-weight: 500;
  margin-right: auto;
}
.rows small {
  color: var(--muted);
  white-space: nowrap;
}
fieldset {
  display: grid;
  gap: 10px;
  padding: 0;
  border: 0;
  margin: 0;
}
fieldset select {
  flex: 1;
}
</style>
