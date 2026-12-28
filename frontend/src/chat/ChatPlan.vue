<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ArrowUp, Check, Clipboard, Download, Plus, RefreshCw, Trash2 } from 'lucide-vue-next'
import { api, copy, saveText, notify } from '../api'
import { useAction, useLoad } from '../workspace/common'
import { textOf, contentParts } from './protocol'
import { threadPath } from './generation'
import type { Chat } from './useChat'

type Item = { text: string; status: 'pending' | 'in_progress' | 'completed' }
type Plan = { items: Item[]; revision: string }
const { thread, chat } = defineProps<{ thread: string; chat: Chat }>()
const path = threadPath(thread) + '/plan'
const plan = ref<Plan>({ revision: '', items: [] })
const entry = ref('')
const editing = ref(false)
const { perform, busy } = useAction()
const { error, reload, loading } = useLoad(async () => {
  const result = await api<Plan>(path)
  if (!editing.value) plan.value = result
})
const items = computed(() => plan.value.items)
const count = computed(() => items.value.filter((v) => v.status === 'completed').length)
const markdown = computed(() =>
  items.value.map((item) => '- [' + (item.status === 'completed' ? 'x' : ' ') + '] ' + item.text).join('\n')
)
const calls = computed(
  () =>
    chat.turns[0]
      .flatMap(contentParts)
      .filter(
        (x) =>
          x.type === 'tool-call' && x.provenance?.function_name === 'update_plan' && x.result != null && !x.isError
      ).length
)
watch(calls, () => {
  if (!editing.value) void reload()
})
const detected = computed(() => {
  for (const msg of chat.turns[0].slice().reverse()) {
    if (msg.role !== 'assistant') continue
    const next: Item[] = []
    for (const line of textOf(msg).split('\n')) {
      const match = /^\s*[-*+]\s+\[([ xX])\]\s+(.{1,512})$/.exec(line)
      if (match) next.push({ text: match[2].trim(), status: match[1] === ' ' ? 'pending' : 'completed' })
    }
    if (next.length) return next.slice(0, 64)
  }
  return []
})
function update(next: Item[]) {
  perform(async () => {
    plan.value = await api<Plan>(path, { revision: plan.value.revision, items: next }, 'PUT')
    entry.value = ''
    editing.value = false
  })
}
function add() {
  if (entry.value.trim()) update([...items.value, { text: entry.value.trim(), status: 'pending' }])
}
function status(i: number, v: Item['status']) {
  update(
    items.value.map((item, k) => ({
      ...item,
      status: k === i ? v : v === 'in_progress' && item.status === 'in_progress' ? 'pending' : item.status,
    }))
  )
}
function move(i: number) {
  const next = items.value.slice()
  next.splice(i - 1, 0, ...next.splice(i, 1))
  update(next)
}
function restore() {
  editing.value = false
  void reload()
}
function download() {
  void saveText('BQTrain-待办.md', markdown.value + '\n').catch(chat.report)
}
function extract() {
  if (!detected.value.length) {
    notify('最近的回复没有 Markdown 待办列表', 'info')
    return
  }
  update(detected.value)
}
</script>
<template>
  <div class="stack plan">
    <div class="between">
      <b>已完成 {{ count }} / {{ items.length }}</b>
      <div class="row">
        <button class="icon" title="刷新待办" :disabled="busy || loading" @click="restore">
          <RefreshCw :size="14" />
        </button>
        <button class="icon" title="复制为 Markdown" :disabled="!items.length" @click="copy(markdown)">
          <Clipboard :size="14" />
        </button>
        <button class="icon" title="保存为 Markdown" :disabled="!items.length" @click="download">
          <Download :size="14" />
        </button>
      </div>
    </div>
    <progress v-if="items.length" :value="count" :max="items.length" />
    <p v-if="error" class="error">{{ error }}</p>
    <p v-if="!items.length && !loading" class="hint">可在这里手动添加待办，也可在推理参数中启用助手提议更新。</p>
    <button class="secondary" v-if="detected.length && !items.length" :disabled="busy" @click="extract">
      从最近的清单提取 {{ detected.length }} 项
    </button>
    <fieldset :disabled="busy || loading">
      <div class="task" v-for="(item, i) in items" :key="i">
        <div class="row">
          <input
            type="checkbox"
            :aria-label="'完成 ' + item.text"
            :checked="item.status === 'completed'"
            @change="status(i, item.status === 'completed' ? 'pending' : 'completed')"
          />
          <input
            class="fill"
            :aria-label="'待办 ' + (i + 1)"
            v-model="item.text"
            :class="{ done: item.status === 'completed' }"
            maxlength="512"
            @input="editing = true"
            @keydown.enter.prevent="update(items)"
          />
          <button class="icon" title="上移一项" :disabled="i === 0" @click="move(i)">
            <ArrowUp :size="14" />
          </button>
          <button class="icon" title="删除待办" @click="update(items.filter((_, k) => i !== k))">
            <Trash2 :size="14" />
          </button>
        </div>
        <button
          class="stage"
          :class="{ tinted: item.status === 'in_progress' }"
          v-if="item.status !== 'completed'"
          @click="status(i, item.status === 'pending' ? 'in_progress' : 'pending')"
        >
          {{ item.status === 'in_progress' ? '进行中 · 暂停' : '标为进行中' }}
        </button>
      </div>
      <div v-if="editing" class="end">
        <button @click="restore">放弃编辑</button>
        <button class="secondary" :disabled="items.some((v) => !v.text.trim())" @click="update(items)">
          <Check :size="14" />
          保存修改
        </button>
      </div>
      <form class="row" @submit.prevent="add" v-if="items.length < 64">
        <input class="fill" v-model="entry" placeholder="添加待办…" maxlength="512" />
        <button class="primary" title="添加待办" :disabled="!entry.trim()"><Plus :size="15" /></button>
      </form>
    </fieldset>
  </div>
</template>
<style scoped>
.plan {
  gap: 12px;
  font-size: 13px;
}
progress {
  height: 6px;
  width: 100%;
  accent-color: var(--accent);
}
fieldset {
  border: 0;
  padding: 0;
  margin: 0;
  min-width: 0;
  display: grid;
  gap: 10px;
}
.fill {
  flex: 1;
  min-width: 0;
}
.task input:not([type='checkbox']) {
  background: var(--bg);
  border-color: transparent;
  font-size: 13px;
  padding: 8px;
}
.task input:focus {
  border-color: var(--accent);
}
.done {
  text-decoration: line-through;
  color: var(--muted);
}
.stage {
  margin: 4px 0 0 23px;
  font-size: 11px;
  color: var(--muted);
  padding: 2px 6px;
}
.stage.tinted {
  background: var(--tint);
  color: var(--accent);
}
.hint {
  color: var(--muted);
  line-height: 1.65;
}
.error {
  color: var(--danger);
}
</style>
