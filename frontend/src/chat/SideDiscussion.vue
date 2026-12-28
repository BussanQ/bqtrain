<script setup lang="ts">
import { ref, computed, onBeforeUnmount, onDeactivated, nextTick, watch } from 'vue'
import { blockquote } from './quotes'
import { Quote, Plus, Send, Square, Trash2, Copy, RotateCcw } from 'lucide-vue-next'
import { api, copy, notify } from '../api'
import { modelRequestID } from './protocol'
import { date, useLoad } from '../workspace/common'
import type { Chat } from './useChat'
import { threadPath } from './generation'
import Markdown from './Markdown.vue'

type Entry = { id: string; title: string; revision: string; count: number; updated: number }
type Side = Entry & { tip: string; turns: { role: string; text: string; model?: string; at?: number }[] }
type Check = { messages: { role: string; content: string }[]; review: string }
const { chat, thread } = defineProps<{ chat: Chat; thread: string }>()
const path = threadPath(thread) + '/side-chats'
const chats = ref<Entry[]>([])
const current = ref<Side>()
const question = ref(''),
  field = ref<HTMLTextAreaElement>()
const earlier = ref(false),
  working = ref(false),
  error = ref('')
const review = ref<Check>()
const bottom = ref<HTMLElement>()
const deleted = ref<{ id: string; revision: string; until: number }>()
const model = computed(() => chat.primary.model)
const tip = computed(() => current.value?.tip || chat.turns[0].at(-1)?.id)
let timer = 0
let task: AbortController | undefined
const { reload, error: loadError } = useLoad(async () => {
  chats.value = (await api(path)).chats
})
const scroll = () => nextTick(() => bottom.value?.scrollIntoView({ block: 'nearest' }))
watch(
  [question, tip, () => model.value && modelRequestID(model.value), () => model.value?.provider?.updated_at],
  () => {
    review.value = undefined
    error.value = ''
  }
)
watch(
  () => chat.sideSelection,
  (pending) => {
    if (!pending || pending.thread !== thread) return
    chat.sideSelection = undefined
    if (working.value) {
      notify('请等待旁聊完成后再添加引用。', 'info')
      return
    }
    const next = question.value + (question.value ? '\n\n' : '') + blockquote(pending.text) + '\n\n'
    if (next.length > 10000) {
      notify('旁聊问题最多 10000 个字符，请缩小选择范围。', 'info')
      return
    }
    earlier.value = false
    question.value = next
    void nextTick(() => {
      field.value?.focus()
      field.value?.setSelectionRange(next.length, next.length)
    })
  },
  { immediate: true }
)
async function open(id?: string) {
  if (working.value) return
  working.value = true
  try {
    current.value = id ? await api<Side>(path + '?id=' + encodeURIComponent(id)) : undefined
    question.value = ''
    earlier.value = false
    error.value = ''
    review.value = undefined
    await scroll()
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
function reset() {
  task?.abort()
  clearTimeout(timer)
}
onDeactivated(reset)
onBeforeUnmount(reset)
async function remove(item: Entry) {
  if (working.value) return
  working.value = true
  try {
    deleted.value = await api(path, { id: item.id, revision: item.revision }, 'DELETE')
    if (item.id === current.value?.id) {
      current.value = undefined
      review.value = undefined
    }
    clearTimeout(timer)
    timer = window.setTimeout(() => (deleted.value = undefined), 15000)
    await reload()
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
async function undo() {
  if (!deleted.value || working.value) return
  const value = deleted.value
  working.value = true
  try {
    await api(path + '/restore', value)
    deleted.value = undefined
    await reload()
    working.value = false
    await open(value.id)
  } catch (e) {
    chat.report(e)
  } finally {
    working.value = false
  }
}
async function send() {
  if (!question.value.trim() || working.value || !tip.value) return
  const chosen = model.value
  if (!chosen) {
    chat.choose()
    return
  }
  const run = new AbortController()
  task = run
  working.value = true
  error.value = ''
  try {
    const provider = chosen.provider
    const body = {
      question: question.value.trim(),
      id: current.value?.id,
      revision: current.value?.revision,
      tip: tip.value,
      model: modelRequestID(chosen),
      provider: provider?.id,
      version: provider?.updated_at,
    }
    if (provider && !review.value) {
      const next = await api<Check>(path + '/review', body, 'POST', {}, run.signal)
      if (!run.signal.aborted && chosen === model.value && body.tip === tip.value) review.value = next
      return
    }
    if (!provider && !chat.models.loaded(chosen)) {
      if (chat.active) {
        notify('请在当前生成结束后加载所选模型。', 'info')
        return
      }
      await chat.models.load(chosen, true)
      if (!chat.models.loaded(chosen) || run.signal.aborted) return
    }
    const reply = await api<Side>(
      path,
      { ...body, share: !!provider, review: review.value?.review },
      'POST',
      {},
      run.signal
    )
    if (run.signal.aborted) return
    current.value = reply
    question.value = ''
    review.value = undefined
    earlier.value = false
    await reload()
    await scroll()
  } catch (e) {
    if (!run.signal.aborted) error.value = e instanceof Error ? e.message : String(e)
    review.value = undefined
  } finally {
    working.value = false
    task = undefined
  }
}
</script>
<template>
  <div class="discussion stack">
    <div class="between">
      <button class="secondary" :disabled="working" @click="open()">
        <Plus :size="14" />
        新旁聊
      </button>
      <button :aria-expanded="earlier" @click="earlier = !earlier">之前的旁聊 · {{ chats.length }}</button>
    </div>
    <p v-if="loadError" class="issue">{{ loadError }}</p>
    <div v-if="deleted" class="between">
      <span>已删除旁聊</span>
      <button :disabled="working" @click="undo">
        <RotateCcw :size="14" />
        撤销
      </button>
    </div>
    <div v-if="earlier" class="history">
      <div v-for="entry in chats" :key="entry.id" class="row">
        <button class="fill" :disabled="working" @click="open(entry.id)">
          <b class="truncate">{{ entry.title }}</b>
          <small>{{ date(entry.updated) }} · {{ entry.count }} 条消息</small>
        </button>
        <button :title="'删除旁聊 ' + entry.title" class="icon" :disabled="working" @click="remove(entry)">
          <Trash2 :size="14" />
        </button>
      </div>
      <p v-if="!chats.length">还没有旁聊。</p>
    </div>
    <p class="hint">围绕当前分支的文字提问，回答仅保存在这段旁聊中。不会使用附件、记忆和工具。</p>
    <div v-if="current" class="stack">
      <div v-for="(turn, i) in current.turns" :key="i" class="turn" :class="{ mine: turn.role === 'user' }">
        <div class="between">
          <b class="truncate">{{ turn.role === 'user' ? '我' : turn.model || '助手' }}</b>
          <button
            v-if="turn.role === 'assistant'"
            class="icon"
            title="添加到主对话"
            :disabled="chat.preparing || thread !== chat.primary.thread?.id"
            @click="chat.addQuote(turn.text)"
          >
            <Quote :size="14" />
          </button>
          <button class="icon" title="复制消息" @click="copy(turn.text)"><Copy :size="14" /></button>
        </div>
        <Markdown :text="turn.text" />
      </div>
    </div>
    <small ref="bottom" class="truncate">使用 {{ model?.name || '主对话所选模型' }}</small>
    <p v-if="error" class="issue" role="alert">{{ error }}</p>
    <form class="stack" @submit.prevent="send">
      <textarea
        ref="field"
        v-model="question"
        aria-label="旁聊问题"
        rows="3"
        maxlength="10000"
        placeholder="就以上内容单独提问…"
        :disabled="working"
        @keydown.ctrl.enter.prevent="send"
        @keydown.meta.enter.prevent="send"
      />
      <div class="review" v-if="review">
        <strong>即将发送给 {{ model?.provider?.display_name }}</strong>
        <p>请核对下列文字。外部服务可能按用量计费。</p>
        <pre v-for="(m, i) in review.messages" :key="i">{{ m.content }}</pre>
      </div>
      <div class="end">
        <button type="button" v-if="working && task" @click="task.abort()">
          <Square :size="13" />
          停止旁聊
        </button>
        <button type="button" v-if="review && !working" @click="review = undefined">取消</button>
        <button v-if="!working" class="primary" :disabled="!question.trim() || !tip">
          <Send :size="14" />
          {{ !model ? '选择模型' : review ? '确认发给外部模型' : model.provider ? '核对发送内容' : '发送旁聊' }}
        </button>
      </div>
    </form>
  </div>
</template>
<style scoped>
.discussion {
  font-size: 13px;
  gap: 12px;
}
small,
.hint {
  color: var(--muted);
  line-height: 1.6;
}
.history {
  max-height: 220px;
  overflow: auto;
}
.fill {
  flex: 1;
  min-width: 0;
  display: grid;
  text-align: left;
  justify-content: stretch;
  gap: 3px;
  padding: 10px 6px;
}
.turn {
  padding: 10px;
  border-radius: 10px;
  min-width: 0;
  background: var(--bg);
}
.turn.mine {
  background: var(--tint);
}
.turn :deep(.markdown) {
  font-size: 13px;
}
.issue {
  color: var(--danger);
  overflow-wrap: anywhere;
}
form {
  position: sticky;
  bottom: 0;
  background: var(--surface);
  padding: 8px 0;
  gap: 9px;
}
textarea {
  resize: vertical;
}
.review {
  font-size: 12px;
  max-height: 200px;
  overflow: auto;
  word-break: break-word;
}
pre {
  white-space: pre-wrap;
  margin: 7px 0;
}
</style>
