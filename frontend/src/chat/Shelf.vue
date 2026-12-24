<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { ArrowUpRight, Bot, BookOpen, Search, UserRound } from 'lucide-vue-next'
import { api, navigate } from '../api'
import type { Chat } from './useChat'
import type { Person, PromptEntry } from './people'
import { promptText, type PromptList } from './prompts'
import Dialog from './Dialog.vue'

const { chat } = defineProps<{ chat: Chat }>()
const prompts = chat.panel === 'prompts'
const entries = ref<PromptEntry[]>([])
const lists = ref<PromptList[]>([])
const listID = ref('')
const source = computed(() => {
  const list = lists.value.find((v) => v.id === listID.value)
  if (!list) return entries.value
  return [
    { ...list, text: promptText(list), name: '插入完整列表' },
    ...list.items.map((text, i) => ({ ...list, id: list.id + '-' + i, name: '第 ' + (i + 1) + ' 条', text })),
  ]
})
const people = ref<Person[]>([])
const term = ref('')
const pending = ref(true)
const matches = computed(() =>
  prompts
    ? source.value.filter((e) => [e.name, e.text].join(' ').toLowerCase().includes(term.value.toLowerCase()))
    : people.value.filter((e) =>
        [e.name, e.description].join(' ').toLowerCase().includes(term.value.toLowerCase())
      )
)
onMounted(async () => {
  try {
    if (prompts) {
      const [e, l] = await Promise.all([api('/api/prompts/entries'), api('/api/prompts/lists')])
      entries.value = e.entries
      lists.value = l.lists
      if (!entries.value.length && lists.value.length) listID.value = lists.value[0].id
    } else people.value = (await api('/api/characters')).characters
  } catch (e) {
    chat.report(e)
  } finally {
    pending.value = false
  }
})
function select(item: Person | PromptEntry) {
  if ('text' in item) {
    chat.draft = [chat.draft, item.text].filter(Boolean).join('\n')
    chat.close()
  } else void chat.startScene([item.id])
}
function go(page: string) {
  chat.close()
  navigate(page)
}
</script>
<template>
  <Dialog :title="prompts ? '插入提示词' : '选择助手或角色'" :width="540" @close="chat.close">
    <div class="row">
      <Search :size="16" />
      <input
        v-model="term"
        autofocus
        type="search"
        placeholder="搜索"
        @keydown.enter.prevent="matches[0] && select(matches[0])"
      />
    </div>
    <select v-if="prompts && lists.length" v-model="listID" class="scope" aria-label="提示词列表">
      <option value="">单条提示词</option>
      <option v-for="list in lists" :key="list.id" :value="list.id">
        {{ list.name }} · {{ list.items.length }} 条
      </option>
    </select>
    <div class="list">
      <button v-for="item in matches" :key="item.id" :disabled="!chat.idle" @click="select(item)">
        <component :is="'text' in item ? BookOpen : item.assistant ? Bot : UserRound" :size="17" />
        <div>
          <b>{{ item.name }}</b>
          <span class="truncate">
            {{ 'text' in item ? item.text : item.description || item.systemPrompt || '打开新的角色对话' }}
          </span>
        </div>
      </button>
      <p v-if="!matches.length" class="empty muted">
        {{
          pending
            ? '正在读取…'
            : term
              ? '没有匹配项'
              : prompts
                ? '还没有提示词，可在提示词库中创建。'
                : '还没有助手或角色。'
        }}
      </p>
    </div>
    <template #footer>
      <button v-if="prompts" class="secondary" @click="go('prompts')">
        管理提示词
        <ArrowUpRight :size="14" />
      </button>
      <template v-else>
        <button class="secondary" @click="go('assistants')">
          管理助手
          <ArrowUpRight :size="14" />
        </button>
        <button class="secondary" @click="go('characters')">
          管理角色
          <ArrowUpRight :size="14" />
        </button>
      </template>
    </template>
  </Dialog>
</template>
<style scoped>
.scope {
  margin-top: 12px;
}
.list {
  margin-top: 12px;
  max-height: 52dvh;
  min-height: 150px;
  overflow: auto;
}
.list button {
  justify-content: flex-start;
  text-align: left;
  gap: 11px;
  width: 100%;
  padding: 12px;
}
.list button svg {
  color: var(--accent);
}
.list button div {
  display: grid;
  min-width: 0;
  gap: 4px;
}
.list button span {
  color: var(--muted);
  font-size: 12px;
}
.empty {
  padding: 52px 0;
  text-align: center;
  font-size: 13px;
}
</style>
