<script setup lang="ts">
import { computed, ref, onBeforeUnmount, onDeactivated } from 'vue'
import { Pencil, Pin, Trash2, WandSparkles, Undo2 } from 'lucide-vue-next'
import { api, notify, confirmAction } from '../api'
import { newID } from './protocol'
import { personOptions } from './personOptions'
import { compose, textHistory } from './compose'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'
const { chat } = defineProps<{ chat: Chat }>()
type Action = { id: string; name: string; instruction: string; custom?: boolean }
const builtins: Action[] = [
  {
    id: 'clarify',
    name: '理清要求',
    instruction: '理清任务、目标和限制，让问题具体且可操作。不确定的信息保留为待补充项。',
  },
  { id: 'short', name: '精简表达', instruction: '去掉重复与套话，保留所需细节，缩短长度。' },
  { id: 'proof', name: '校对', instruction: '只修正拼写、语法和标点错误，保留风格与段落。' },
  { id: 'outline', name: '展开步骤', instruction: '把目标分解为有先后关系的清晰要求，标出所需输入和验收方式。' },
  { id: 'tone', name: '专业语气', instruction: '调整成适合工作沟通的清晰、自然、礼貌的表达。' },
]
const open = ref(false),
  loading = ref(false)
const custom = ref<Action[]>([]),
  pinned = ref<string[]>([]),
  editor = ref<Action>(),
  extra = ref('')
const preview = ref<string>(),
  before = ref(''),
  undo = ref<{ old: string; value: string; id?: string }>()
const actions = computed(() =>
  [...builtins, ...custom.value].sort(
    (a, b) => Number(pinned.value.includes(b.id)) - Number(pinned.value.includes(a.id))
  )
)
let run: AbortController | undefined
function close() {
  run?.abort()
  open.value = false
  editor.value = undefined
  preview.value = undefined
}
onBeforeUnmount(close)
onDeactivated(close)
async function show() {
  open.value = true
  before.value = chat.draft
  extra.value = ''
  if (chat.temporary) return
  try {
    const { settings } = await api('/api/chat/settings')
    custom.value = Array.isArray(settings?.rewriteOptions) ? settings.rewriteOptions : []
    pinned.value = Array.isArray(settings?.rewritePinned) ? settings.rewritePinned : []
  } catch (e) {
    chat.report(e)
  }
}
async function put(next: Action[], pins: string[]) {
  try {
    await api('/api/chat/settings', { rewriteOptions: next, rewritePinned: pins }, 'PUT')
    custom.value = next
    pinned.value = pins
    editor.value = undefined
  } catch (e) {
    chat.report(e)
  }
}
function save() {
  const item = editor.value
  if (!item?.name.trim() || !item.instruction.trim()) return
  void put([...custom.value.filter((x) => x.id !== item.id), item], pinned.value)
}
async function remove(a: Action) {
  if (await confirmAction('删除改写方式「' + a.name + '」？'))
    await put(
      custom.value.filter((x) => x.id !== a.id),
      pinned.value.filter((id) => id !== a.id)
    )
}
function pin(a: Action) {
  void put(
    custom.value,
    pinned.value.includes(a.id) ? pinned.value.filter((id) => id !== a.id) : [a.id, ...pinned.value]
  )
}
async function rewrite(instruction: string, reply = false) {
  if (loading.value || !chat.idle) return
  const model = chat.primary.model
  if (!model) {
    close()
    chat.choose()
    return
  }
  const input = reply ? textHistory(chat.turns[0]) : before.value
  if (!input.trim()) return
  const task = new AbortController()
  run = task
  loading.value = true
  try {
    if (!model.provider && !chat.models.loaded(model) && !(await chat.models.load(model))) return
    const description = reply
      ? [
          chat.cast?.scene.userName || chat.cast?.persona?.name,
          chat.cast?.persona?.description,
          before.value && '我想表达 ' + before.value,
        ]
          .filter(Boolean)
          .join('\n')
      : instruction
    const result = await compose(model, reply ? 'reply' : 'rewrite', input, description, task.signal)
    if (result && !task.signal.aborted) preview.value = result.text
  } catch (e) {
    if (!task.signal.aborted) chat.report(e)
  } finally {
    loading.value = false
  }
}
function apply() {
  if (!preview.value?.trim()) return
  if (chat.draft !== before.value) {
    notify('输入框内容已变化，请重新改写。', 'info')
    return
  }
  undo.value = { old: chat.draft, value: preview.value, id: chat.primary.thread?.id }
  chat.draft = preview.value
  close()
  chat.focus()
}
function restore() {
  if (undo.value) chat.draft = undo.value.old
  undo.value = undefined
  chat.focus()
}
defineExpose({ show })
</script>
<template>
  <button
    v-if="undo && undo.id === chat.primary.thread?.id && undo.value === chat.draft"
    class="icon"
    title="撤销改写"
    @click="restore"
  >
    <Undo2 :size="15" />
  </button>
  <button
    class="icon"
    title="改写提示词"
    aria-label="改写提示词"
    :disabled="!chat.idle || (!chat.draft.trim() && !(chat.cast && chat.hasChat && personOptions.suggestions))"
    @click="show"
  >
    <WandSparkles :size="16" />
  </button>
  <Dialog v-if="open" :title="editor ? '自定义改写' : '改写与起草'" :width="590" @close="close">
    <div v-if="editor" class="rewrite">
      <label>
        名称
        <input maxlength="50" v-model="editor.name" />
      </label>
      <label>
        如何改写
        <textarea rows="5" v-model="editor.instruction" maxlength="4000"></textarea>
      </label>
    </div>
    <div v-else-if="preview !== undefined" class="rewrite">
      <details>
        <summary>原始草稿</summary>
        <p style="white-space: pre-wrap">{{ before }}</p>
      </details>
      <label>
        可编辑预览
        <textarea v-model="preview" rows="10"></textarea>
      </label>
    </div>
    <div v-else class="rewrite">
      <small>{{ chat.primary.model?.name || '请先选择模型' }} · 仅生成草稿，不会发送消息</small>
      <button
        v-if="chat.cast && chat.hasChat && personOptions.suggestions"
        class="secondary"
        :disabled="loading"
        @click="rewrite('', true)"
      >
        参考当前对话和我的身份代写回复
      </button>
      <div class="row" v-for="a of actions" :key="a.id">
        <button class="action" :disabled="!before.trim() || loading" @click="rewrite(a.instruction)">
          <b>{{ a.name }}</b>
          <small>{{ a.instruction }}</small>
        </button>
        <button
          v-if="!chat.temporary"
          :title="pinned.includes(a.id) ? '取消置顶' : '置顶'"
          class="icon"
          @click="pin(a)"
        >
          <Pin :size="14" :fill="pinned.includes(a.id) ? 'currentColor' : 'none'" />
        </button>
        <template v-if="a.custom && !chat.temporary">
          <button class="icon" title="编辑" @click="editor = { ...a }"><Pencil :size="14" /></button>
          <button class="icon danger" title="删除" @click="remove(a)"><Trash2 :size="14" /></button>
        </template>
      </div>
      <button
        v-if="!chat.temporary"
        class="secondary"
        @click="editor = { id: newID(), name: '', instruction: '', custom: true }"
      >
        添加改写方式
      </button>
      <textarea v-model="extra" rows="2" placeholder="只使用一次的改写要求"></textarea>
    </div>
    <template #footer>
      <button @click="editor ? (editor = undefined) : close()">{{ loading ? '停止' : '取消' }}</button>
      <button
        v-if="editor"
        class="primary"
        :disabled="!editor.name.trim() || !editor.instruction.trim()"
        @click="save"
      >
        保存
      </button>
      <template v-else-if="preview !== undefined">
        <button @click="preview = undefined">重新选择</button>
        <button class="primary" :disabled="!preview.trim()" @click="apply">放入输入框</button>
      </template>
      <button
        v-else
        class="primary"
        :disabled="loading || !before.trim() || !extra.trim()"
        @click="rewrite(extra)"
      >
        {{ loading ? '生成中…' : '改写' }}
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.rewrite,
.rewrite label {
  display: grid;
  gap: 10px;
}
.rewrite small {
  color: var(--muted);
  font-size: 12px;
}
.action {
  display: grid;
  justify-items: start;
  flex: 1;
  min-width: 0;
  white-space: normal;
  word-break: break-word;
  text-align: left;
  padding: 7px;
}
</style>
