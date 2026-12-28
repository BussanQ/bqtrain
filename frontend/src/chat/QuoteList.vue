<script setup lang="ts">
import { ref } from 'vue'
import { Quote as QuoteIcon, X } from 'lucide-vue-next'
import type { Chat } from './useChat'
import { quoteComments, quoteSize, type Quote } from './quotes'
import Dialog from './Dialog.vue'
const { chat } = defineProps<{ chat: Chat }>()
const editing = ref<Quote>()
function remove(id: string) {
  if (chat.preparing) return
  chat.quotes = chat.quotes.filter((q) => q.id !== id)
  if (editing.value?.id === id) editing.value = undefined
  chat.focus()
}
function save() {
  const next = editing.value
  if (!next || !next.text.trim() || chat.preparing) return
  const index = chat.quotes.findIndex((q) => q.id === next.id)
  if (index >= 0) chat.quotes.splice(index, 1, { ...next, text: next.text.trim() })
  editing.value = undefined
  chat.focus()
}
</script>
<template>
  <div class="quote-list" aria-label="消息引用">
    <div class="between">
      <strong>
        <QuoteIcon :size="14" />
        引用 · {{ chat.quotes.length }}
      </strong>
      <button
        v-if="chat.quotes.length > 1"
        :disabled="chat.preparing"
        @click="
          () => {
            chat.quotes = []
            chat.focus()
          }
        "
      >
        全部移除
      </button>
    </div>
    <div class="quotes-scroll">
      <div v-for="(q, i) in chat.quotes" class="citation" :key="q.id">
        <button
          class="edit-quote"
          type="button"
          :disabled="chat.preparing"
          :aria-label="'编辑引用 ' + (i + 1)"
          :title="q.text"
          @click="editing = { ...q }"
        >
          <span class="truncate">{{ q.text }}</span>
          <small class="truncate">{{ q.comment || '添加备注…' }}</small>
        </button>
        <button
          type="button"
          class="icon"
          :title="'移除引用 ' + (i + 1)"
          :disabled="chat.preparing"
          @click="remove(q.id)"
        >
          <X :size="13" />
        </button>
      </div>
    </div>
  </div>
  <Dialog v-if="editing" title="编辑引用" :width="520" @close="editing = undefined">
    <form id="edit-quote" class="stack" @submit.prevent="save">
      <label>
        所选文本
        <textarea rows="7" v-model="editing.text" :maxlength="quoteSize" required></textarea>
      </label>
      <label>
        备注
        <textarea
          rows="3"
          v-model="editing.comment"
          :maxlength="quoteComments"
          placeholder="添加备注（可选）…"
        ></textarea>
      </label>
    </form>
    <template #footer>
      <button type="button" class="secondary" @click="remove(editing.id)">移除引用</button>
      <button type="submit" form="edit-quote" class="primary" :disabled="!editing.text.trim() || chat.preparing">
        保存引用
      </button>
    </template>
  </Dialog>
</template>
<style scoped>
.quote-list {
  padding: 5px 10px 8px;
  min-width: 0;
  font-size: 12px;
}
strong {
  display: flex;
  align-items: center;
  gap: 5px;
  color: var(--muted);
}
.quotes-scroll {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(245px, 100%), 1fr));
  gap: 6px;
  margin-top: 4px;
  overflow: auto;
  max-height: 132px;
}
.citation {
  display: flex;
  align-items: center;
  background: var(--soft);
  border-left: 3px solid var(--accent);
  border-radius: 7px;
  padding-right: 5px;
  min-width: 0;
}
.edit-quote {
  display: grid;
  gap: 3px;
  min-width: 0;
  flex: 1;
  justify-content: stretch;
  text-align: left;
  padding: 7px 10px;
  white-space: normal;
}
.edit-quote > * {
  display: block;
  font-size: 13px;
  white-space: nowrap;
}
.edit-quote small {
  color: var(--muted);
  font-size: 12px;
}
#edit-quote textarea {
  width: 100%;
  margin-top: 7px;
}
</style>
