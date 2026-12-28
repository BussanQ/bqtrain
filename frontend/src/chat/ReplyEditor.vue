<script setup lang="ts">
import { computed, ref, onMounted, onBeforeUnmount, onDeactivated } from 'vue'
import { api, notify, saveText, upload } from '../api'
import { compose, textHistory } from './compose'
import { threadPath, type Lane } from './generation'
import { branch, contentParts, newID, textOf, type Message } from './protocol'
import type { Chat } from './useChat'
import Dialog from './Dialog.vue'
const { chat, lane, message, start } = defineProps<{ chat: Chat; lane: Lane; message: Message; start: boolean }>()
const emit = defineEmits<{ close: [] }>()
const initial = textOf(message)
const draft = ref(initial),
  loading = ref(false),
  continued = ref(false)
const available = computed(
  () =>
    !message.metadata?.researchRunId &&
    !message.metadata?.bq?.citations?.length &&
    !message.attachments?.length &&
    contentParts(message).every((p) => ['text', 'reasoning', 'thinking'].includes(p.type))
)
const controller = new AbortController()
function close() {
  controller.abort()
  emit('close')
}
onBeforeUnmount(() => controller.abort())
onDeactivated(close)
async function more() {
  const model = lane.model
  if (!model) {
    close()
    chat.choose()
    return
  }
  if (!available.value || loading.value) return
  loading.value = true
  try {
    if (!model.provider && !chat.models.loaded(model) && !(await chat.models.load(model))) return
    const history = branch(lane.messages, message.id).slice(0, -1)
    const text = textHistory([...history, { ...message, content: [{ type: 'text', text: draft.value }] }])
    const result = await compose(model, 'continue', text, '', controller.signal)
    if (result && !controller.signal.aborted) {
      draft.value += result.text
      continued.value = true
    }
  } catch (e) {
    if (!controller.signal.aborted) chat.report(e)
  } finally {
    loading.value = false
  }
}
onMounted(() => {
  if (start) void more()
})
async function save() {
  if (!chat.idle || !lane.thread || !draft.value.trim() || draft.value === initial) return
  loading.value = true
  const id = message.threadId
  const thread = lane.thread
  try {
    const text = draft.value
    const wasContinued = continued.value && text.startsWith(initial)
    const revision: Message = thread.ephemeral
      ? {
          id: newID(),
          threadId: id,
          parentId: message.parentId,
          role: 'assistant',
          createdAt: Date.now(),
          content: [{ type: 'text', text }],
          metadata: { revisedFrom: message.id, continued: wasContinued, editedAt: Date.now() },
        }
      : await api(threadPath(id) + '/revise', { id: message.id, text, original: initial, continued: wasContinued })
    if (lane.thread?.id !== id) return
    if (!thread.ephemeral && lane.messages.length > 1 && !lane.messages.some((m) => m.parentId)) {
      const row = await api(threadPath(id) + '/messages')
      lane.messages = row.messages
    } else lane.messages.push(revision)
    lane.tip = revision.id
    lane.undoRewind = undefined
    if (!thread.ephemeral) void chat.refreshHistory().catch(chat.report)
    close()
  } catch (e) {
    chat.report(e)
  } finally {
    loading.value = false
  }
}
async function addSource() {
  if (!chat.projectId || chat.temporary) return
  loading.value = true
  try {
    const data = new FormData()
    data.set(
      'file',
      new File([draft.value], 'reply-' + message.id.slice(0, 18) + '.md', { type: 'text/markdown' })
    )
    await upload('/api/rag/projects/' + encodeURIComponent(chat.projectId) + '/documents', data)
    notify('已提交到当前项目的资料库')
  } catch (e) {
    chat.report(e)
  } finally {
    loading.value = false
  }
}
</script>
<template>
  <Dialog title="编辑回复" :width="710" @close="close">
    <div class="reply">
      <small>保存后新建文本分支，原回复和工具记录保持不变。</small>
      <textarea autofocus aria-label="回复正文" rows="13" v-model="draft" :disabled="loading"></textarea>
      <div class="row">
        <button class="secondary" :disabled="loading || !available || !draft.trim()" @click="more">
          继续生成
        </button>
        <button
          class="secondary"
          :disabled="!draft.trim()"
          @click="saveText('reply.md', draft).catch(chat.report)"
        >
          导出 Markdown
        </button>
        <button
          v-if="chat.projectId && !chat.temporary"
          class="secondary"
          :disabled="loading || !draft.trim()"
          @click="addSource"
        >
          保存到项目资料
        </button>
      </div>
      <small v-if="!available">带有来源、附件或工具记录的消息只可修改文本。</small>
    </div>
    <template #footer>
      <button @click="close">{{ loading ? '停止' : '取消' }}</button>
      <button
        class="primary"
        @click="save"
        :disabled="loading || !chat.idle || !draft.trim() || draft === initial"
      >
        {{ loading ? '处理中…' : '保存为新分支' }}
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.reply {
  display: grid;
  gap: 10px;
}
small {
  color: var(--muted);
}
textarea {
  max-height: 58vh;
  line-height: 1.65;
}
</style>
