<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import {
  ArrowDown,
  ArrowUp,
  CornerDownRight,
  Copy,
  GripVertical,
  ListOrdered,
  Pause,
  Pencil,
  Play,
  RefreshCw,
  Trash2,
  X,
} from 'lucide-vue-next'
import { copy } from '../api'
import { prefs } from '../preferences'
import type { Chat } from './useChat'
import type { QueuedPrompt } from './promptQueue'
const { chat } = defineProps<{ chat: Chat }>()
const q = chat.promptQueue
const items = computed(() => q.queue.items)
const edit = ref(''),
  text = ref(''),
  drag = ref(''),
  over = ref('')
watch(items, (rows) => {
  if (!rows.some((v) => v.id === edit.value)) edit.value = ''
})
async function start(item: QueuedPrompt) {
  if (!q.paused) await q.pause()
  edit.value = item.id
  text.value = item.text
}
async function save() {
  if (await q.update('edit', { id: edit.value, text: text.value })) edit.value = ''
}
function move(id: string, index: number) {
  over.value = drag.value = ''
  if (id && index >= 0 && index < items.value.length && items.value[index].id !== id)
    void q.update('move', { id, index })
}
</script>
<template>
  <section v-if="items.length || (q.available && chat.active)" class="outbox" aria-label="待发队列">
    <div class="bar">
      <ListOrdered :size="14" />
      <span aria-live="polite">
        {{ items.length ? '待发 ' + items.length : '继续提问' }} {{ q.paused ? '· 已暂停' : '' }}
      </span>
      <label class="auto">
        <input type="checkbox" v-model="prefs.queuePrompts" />
        回车排队
      </label>
      <template v-if="items.length">
        <button :disabled="q.writing || !!edit" @click="q.update(q.paused ? 'resume' : 'pause')">
          <Play v-if="q.paused" :size="13" />
          <Pause v-else :size="13" />
          {{ q.paused ? '继续队列' : '暂停队列' }}
        </button>
        <button title="刷新队列" :disabled="q.writing" @click="q.refresh"><RefreshCw :size="13" /></button>
        <button title="清空队列" :disabled="q.writing" @click="q.update('clear')"><Trash2 :size="13" /></button>
      </template>
    </div>
    <ol v-if="items.length">
      <li
        v-for="(item, i) of items"
        :key="item.id"
        :class="{ over: over === item.id }"
        @dragover.prevent="over = item.id"
        @drop.prevent="move(drag, i)"
        @dragleave="over = ''"
      >
        <template v-if="item.id === edit">
          <textarea
            rows="2"
            aria-label="编辑待发消息"
            v-model="text"
            @keydown.esc="edit = ''"
            @keydown.ctrl.enter.prevent="save"
          />
          <button :disabled="q.writing" @click="save">保存</button>
          <button @click="edit = ''">取消</button>
        </template>
        <template v-else>
          <button
            title="拖动排序或按 Alt + 上下方向键"
            draggable="true"
            @dragstart="drag = item.id"
            @dragend="over = drag = ''"
            @keydown.alt.up.prevent="move(item.id, i - 1)"
            @keydown.alt.down.prevent="move(item.id, i + 1)"
          >
            <GripVertical :size="14" />
          </button>
          <span class="label" :title="item.text" @dblclick="start(item)">
            {{ i + 1 }}. {{ item.text }}
            {{ item.attachments?.length ? '（' + item.attachments.length + ' 个附件）' : '' }}
          </span>
          <button v-if="i > 0" @click="move(item.id, i - 1)" title="上移"><ArrowUp :size="13" /></button>
          <button v-if="i + 1 < items.length" @click="move(item.id, i + 1)" title="下移">
            <ArrowDown :size="13" />
          </button>
          <button @click="start(item)" title="编辑待发消息"><Pencil :size="13" /></button>
          <button @click="copy(item.text)" title="复制待发消息"><Copy :size="13" /></button>
          <button
            :title="chat.active ? '打断当前回复并优先发送' : '立即发送，保持其余消息的暂停状态'"
            :disabled="!q.canAdd || !!edit || chat.preparing"
            @click="q.sendNow(item.id)"
          >
            <CornerDownRight :size="13" />
            {{ chat.active ? '优先发送' : '立即发送' }}
          </button>
          <button title="移除待发消息" :disabled="q.writing" @click="q.update('remove', { id: item.id })">
            <X :size="14" />
          </button>
        </template>
      </li>
    </ol>
  </section>
</template>
<style scoped>
.outbox {
  font-size: 12px;
  color: var(--muted);
  margin: 0 6px 6px;
  max-width: 100%;
  min-width: 0;
}
.bar,
.auto,
li,
button {
  display: flex;
  align-items: center;
  gap: 5px;
}
.bar {
  flex-wrap: wrap;
}
.auto {
  margin-left: auto;
}
button {
  color: inherit;
  background: none;
  border: 0;
  border-radius: 6px;
  padding: 5px;
  min-height: 24px;
  font-size: 12px;
  white-space: nowrap;
}
button:hover {
  background: var(--soft);
  color: var(--accent);
}
button[draggable] {
  cursor: grab;
}
ol {
  padding: 0;
  margin: 4px 0;
  max-height: min(165px, 22vh);
  overflow: auto;
}
li {
  border-top: 1px solid var(--border);
  min-width: 0;
  padding-block: 3px;
  gap: 1px;
}
li.over {
  border-color: var(--accent);
}
.label,
textarea {
  flex: 1;
  min-width: 0;
}
.label {
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: var(--text);
}
textarea {
  padding: 6px;
  border-radius: 6px;
}
</style>
